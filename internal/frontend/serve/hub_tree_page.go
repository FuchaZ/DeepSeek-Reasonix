package serve

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"reasonix/internal/contract/config"
	"reasonix/internal/platform/worktree"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
	"reasonix/internal/state/store"
)

// sessionPage is the newest rows of one folder plus the counts of the whole.
type sessionPage struct {
	Status                     *sessionstore.ListingStatus
	Sessions                   []treeSession
	Total, Archived, Remaining int
	// Said is whether any conversation here has had a turn, or a first turn is
	// in flight: what separates a folder with history from one only opened.
	Said bool
}

// workspacePage lists one folder's conversations, hiding what the pickers
// hide: subagent traces and redundant recovery copies. A copy that a pane has
// open stays, because something is driving it. limit bounds the rows built (0
// is all of them); the counts always cover every row the folder lists.
func (h *Hub) workspacePage(root, name string, open map[string]string, window treeWindow, limit int) sessionPage {
	return h.projectPage([]string{root}, []string{name}, open, window, limit)
}

// projectPage lists one project's conversations. names are the spellings the
// sidebar reads the project by — the folder's own and the one the user gave it
// — so a search naming either keeps every row.
func (h *Hub) projectPage(roots []string, names []string, open map[string]string, window treeWindow, limit int) sessionPage {
	status := listingStatusFor(window.progressive)
	listed := []sessionstore.SessionInfo{}
	titlesByDir := map[string]titleSnapshot{}
	byDir := map[string]map[string]sessionstore.SessionInfo{}
	for _, root := range roots {
		dir := SessionDirFor(root)
		if _, seen := byDir[dir]; seen {
			continue
		}
		infos := h.listTreeSessions(dir, status, window.retryMetadata)
		listed = append(listed, infos...)
		titlesByDir[dir] = h.titleCacheFor(dir).snapshot()
		byDir[dir] = make(map[string]sessionstore.SessionInfo, len(infos))
		for _, si := range infos {
			byDir[dir][sessionstore.BranchID(si.Path)] = si
		}
	}
	sortTreeSessions(listed, window.recent)
	heldBy := openLookup(open)
	out := make([]treeSession, 0, min(len(listed), max(limit, 0)))
	var total, archived, remaining, windowed int
	workspaceNamed := window.query != "" && slices.ContainsFunc(names, func(name string) bool {
		return strings.Contains(strings.ToLower(name), window.query)
	})
	// Lineage root -> the row that copies of it fold into, or -1 when that row
	// is past the window. The list is newest-first, so the first copy to arrive
	// is the one still being written.
	lead := map[string]int{}
	dispatch := map[string]dispatchRef{}
	for _, si := range listed {
		dir := filepath.Dir(si.Path)
		byID, titles := byDir[dir], titlesByDir[dir]
		lineage := dir + "\x00" + recoveryLineageRoot(si, byID)
		base := filepath.Base(si.Path)
		if store.IsSubagentTranscriptName(base) {
			continue
		}
		runtimeID := heldBy(si.Path)
		if runtimeID == "" && hiddenRecoveryCopy(si, "") {
			continue
		}
		name := strings.TrimSuffix(base, ".jsonl")
		// A pane driving a copy keeps its own row: folding it away would hide
		// the conversation someone is looking at.
		folds := si.Recovered && runtimeID == ""
		if folds {
			if at, ok := lead[lineage]; ok {
				if at >= 0 {
					out[at].Copies = append(out[at].Copies, treeSession{Path: si.Path, Name: name, Turns: si.Turns})
				}
				continue
			}
		}
		total++
		if si.Archived {
			archived++
		}
		titleOf := rowTitle(titles, si, name)
		matches := window.matchesRow(si, titleOf, name, workspaceNamed)
		inWindow := matches && (limit == 0 || windowed < limit)
		if inWindow {
			windowed++
		}
		if !inWindow && !window.keepsOutsideWindow(si, runtimeID) {
			if matches {
				remaining++
			}
			if folds {
				lead[lineage] = -1
			}
			continue
		}
		title := titleOf()
		if folds {
			lead[lineage] = len(out)
		}
		row := treeSession{
			Path: si.Path, Name: name, Title: title, Turns: si.Turns, RuntimeID: runtimeID, Archived: si.Archived, Pinned: si.Pinned,
			AutoArchivedAt: autoArchivedAtMs(si), Unread: si.Unread, ViewedAt: unreadSinceMs(si), LastActiveAt: activeAtMs(si), Legacy: sessionstore.IsForeignSessionLog(si.Path),
		}
		if window.progressive {
			known := si.CountsKnown
			row.CountsKnown, row.MetadataState = &known, si.MetadataState
		}
		if si.DispatchDepth > 0 && si.DispatchOpener != "" {
			dispatch[si.Path] = dispatchRef{depth: si.DispatchDepth, opener: si.DispatchOpener, path: si.DispatchOpenerPath}
		}
		out = append(out, row)
	}
	unlisted := []treeSession{}
	children := map[string]map[string][]subagentRunView{}
	for _, root := range roots {
		dir := SessionDirFor(root)
		attachVersions(dir, out, h.openSessionsIn(root))
		children[dir] = h.subagentChildren(dir)
		if !window.recent {
			unlisted = append(unlisted, h.unlistedOpenSessions(root, out, listed)...)
		}
	}
	for dir, byParent := range children {
		attachSubagents(out, dir, byParent)
		attachSubagents(unlisted, dir, byParent)
	}
	// Never nil: the frontend iterates rows, and a null blanks the window.
	rows := append(append([]treeSession{}, unlisted...), out...)
	attachDispatchParents(rows, dispatch)
	for _, root := range roots {
		decorateWorkingDirectory(rows, root)
	}
	said := anySaid(listed, unlisted)
	if window.progressive {
		h.prioritizeTreeRows(byDir, rows)
	}
	return sessionPage{Sessions: rows, Total: total + len(unlisted), Archived: archived, Remaining: remaining, Said: said, Status: status}
}

// anySaid reports whether a folder has anything worth listing: a live pane, a
// person's turn, or a counted subject (a host-opened session has one). An
// unknown row's placeholder preview is not a subject.
func anySaid(listed []sessionstore.SessionInfo, unlisted []treeSession) bool {
	if len(unlisted) > 0 {
		return true
	}
	for _, si := range listed {
		if si.Turns > 0 || (si.CountsKnown && strings.TrimSpace(si.Preview) != "") {
			return true
		}
	}
	return false
}

// treeSessionRows is the raw material of one workspace's sidebar rows: what a
// row shows, without subagent traces, covered recovery forks or folded copies.
// Handlers that act on a row (move, pin, viewed, move-to) enumerate from here,
// so they never disagree with what /tree answers. unlisted are the pane-driven
// ones with no transcript yet: the tree pins them above the listed rows.
func (h *Hub) treeSessionRows(root string) (listed, unlisted []sessionstore.SessionInfo) {
	rows := h.listTreeSessions(SessionDirFor(root), listingStatusFor(false), false)
	sortSessions(rows)
	held := openLookup(h.openSessions())
	byID := map[string]map[string]sessionstore.SessionInfo{}
	for _, si := range rows {
		dir := filepath.Dir(si.Path)
		if byID[dir] == nil {
			byID[dir] = map[string]sessionstore.SessionInfo{}
		}
		byID[dir][sessionstore.BranchID(si.Path)] = si
	}
	listed = make([]sessionstore.SessionInfo, 0, len(rows))
	shown := make([]treeSession, 0, len(rows))
	lead := map[string]bool{}
	for _, si := range rows {
		if store.IsSubagentTranscriptName(filepath.Base(si.Path)) {
			continue
		}
		inUse := held(si.Path) != ""
		if !inUse && hiddenRecoveryCopy(si, "") {
			continue
		}
		dir := filepath.Dir(si.Path)
		if si.Recovered && !inUse {
			lineage := dir + "\x00" + recoveryLineageRoot(si, byID[dir])
			if lead[lineage] {
				continue
			}
			lead[lineage] = true
		}
		listed = append(listed, si)
		shown = append(shown, treeSession{Path: si.Path})
	}
	for _, row := range h.unlistedOpenSessions(root, shown, rows) {
		unlisted = append(unlisted, sessionstore.SessionInfo{Path: row.Path})
	}
	return listed, unlisted
}

func sortTreeSessions(listed []sessionstore.SessionInfo, recent bool) {
	if !recent {
		sortSessions(listed)
		return
	}
	slices.SortFunc(listed, func(a, b sessionstore.SessionInfo) int {
		if c := cmp.Compare(activeAtMs(b), activeAtMs(a)); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

func (w treeWindow) keepsOutsideWindow(si sessionstore.SessionInfo, runtimeID string) bool {
	return !w.recent && (runtimeID != "" || si.Pinned && !si.Archived)
}

func decorateWorkingDirectory(rows []treeSession, root string) {
	dir := SessionDirFor(root)
	for i := range rows {
		if filepath.Dir(rows[i].Path) == dir {
			rows[i].WorkspaceRoot = root
			rows[i].Isolated = worktree.IsManagedPath(root, config.DeliveryWorktreeDir())
		}
		decorateWorkingDirectory(rows[i].Copies, root)
		decorateWorkingDirectory(rows[i].Versions, root)
	}
}

// openLookup answers which pane holds a listed path. Canonicalising a path costs
// a stat per ancestor, so it is only paid for a file name some pane holds; on a
// folder of thousands of conversations that is the difference between one
// request and a second of disk.
func openLookup(open map[string]string) func(path string) string {
	names := make(map[string]bool, len(open))
	for held := range open {
		names[strings.ToLower(filepath.Base(held))] = true
	}
	return func(path string) string {
		if !names[strings.ToLower(filepath.Base(path))] {
			return ""
		}
		return open[sessionstore.CanonicalSessionPath(path)]
	}
}

// rowTitle reads a row's title once, on first use: a name the user typed
// outranks the generated one, and without that a rename would be written to the
// sidecar and never show up.
func rowTitle(titles titleSnapshot, si sessionstore.SessionInfo, name string) func() string {
	var title string
	done := false
	return func() string {
		if !done {
			done = true
			mod := int64(0)
			if titles.needsMod(name+".jsonl", si.CustomTitle) {
				mod = sessionstore.SessionContentModTime(si.Path).UnixNano()
			}
			title = titles.display(name+".jsonl", titleSource(si.Preview), mod, si.CustomTitle)
			if title == "" {
				title = previewTitle(si.Preview)
			}
		}
		return title
	}
}

// matchesRow says whether a row is one the window's scope and word are about.
// The word is read against the title, or the name where there is none, and a
// folder whose own name holds it keeps every row.
func (w treeWindow) matchesRow(si sessionstore.SessionInfo, title func() string, name string, workspaceNamed bool) bool {
	if w.hideLegacy && w.query == "" && sessionstore.IsForeignSessionLog(si.Path) {
		return false
	}
	if (w.scope == scopeArchived && !si.Archived) || (w.scope == scopeActive && si.Archived) {
		return false
	}
	if w.query == "" || workspaceNamed {
		return true
	}
	label := title()
	if label == "" {
		label = name
	}
	return strings.Contains(strings.ToLower(label), w.query)
}

func unreadSinceMs(si sessionstore.SessionInfo) int64 {
	if !si.Unread || si.ViewedAt.IsZero() {
		return 0
	}
	return si.ViewedAt.UnixMilli()
}

func activeAtMs(si sessionstore.SessionInfo) int64 {
	if si.LastActivityAt.IsZero() {
		return 0
	}
	return si.LastActivityAt.UnixMilli()
}

func autoArchivedAtMs(si sessionstore.SessionInfo) int64 {
	if si.AutoArchivedAt.IsZero() {
		return 0
	}
	return si.AutoArchivedAt.UnixMilli()
}

type dispatchRef struct {
	depth  int
	opener string
	path   string
}

// attachDispatchParents links a dispatched conversation to the row that opened
// it, when both are in this window. The row keeps its own lifecycle; the link
// only says where it belongs in the list.
func attachDispatchParents(rows []treeSession, dispatch map[string]dispatchRef) {
	if len(dispatch) == 0 {
		return
	}
	present := make(map[string]bool, len(rows))
	for i := range rows {
		present[rows[i].Path] = true
	}
	var byKey map[string]string
	for i := range rows {
		ref, ok := dispatch[rows[i].Path]
		if !ok || ref.depth <= 0 || ref.opener == "" {
			continue
		}
		parent := ""
		if ref.path != "" && present[ref.path] {
			parent = ref.path
		} else if ref.path == "" {
			// Records written before the opener path was stored carry only the
			// peer key; hashing is the fallback, not the everyday cost.
			if byKey == nil {
				byKey = make(map[string]string, len(rows))
				for j := range rows {
					if key := control.PeerKeyForSessionPath(rows[j].Path); key != "" {
						byKey[key] = rows[j].Path
					}
				}
			}
			parent = byKey[ref.opener]
		}
		if parent == "" || parent == rows[i].Path {
			continue
		}
		rows[i].DispatchedFrom = parent
	}
}
