package serve

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"reasonix/internal/contract/agentcomposition"
	"reasonix/internal/contract/config"
	"reasonix/internal/contract/tool"
	"reasonix/internal/session/control"
	"reasonix/internal/state/sessionstore"
)

// dispatchBook is the live lookup from a sender, project and role to the pane
// opened for it. Durable lineage in session metadata recovers that pane after
// its window closes or the host restarts; this table only avoids scanning it
// while the pane is already known.
type dispatchBook struct {
	mu       sync.Mutex
	sessions map[dispatchKey]string
	// pending holds a pane opened in a project the user has not decided about yet;
	// it shows its own trust card, and the next dispatch reuses it.
	pending map[dispatchKey]string
	// threads records, by the sender's session path, what it dispatched and
	// where each task landed. The sidebar's hover card reads it for any
	// session — a live pane or one the user closed long ago.
	threads map[string][]DispatchThread
	open    func(context.Context, OpenRequest, *agentcomposition.Binding) (*Runtime, error)
}

// DispatchThread is one entry in a sender's record of its dispatches: the role
// the target was opened under and the session the task landed on.
type DispatchThread struct {
	Role        string `json:"role,omitempty"`
	SessionPath string `json:"sessionPath,omitempty"`
	Key         string `json:"key,omitempty"`
}

func (b *dispatchBook) noteThread(senderPath, role, targetPath, key string) {
	if senderPath == "" || senderPath == targetPath {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.threads == nil {
		b.threads = map[string][]DispatchThread{}
	}
	for i := range b.threads[senderPath] {
		t := &b.threads[senderPath][i]
		if t.SessionPath == targetPath || (key != "" && t.Key == key) {
			t.Role, t.SessionPath, t.Key = role, targetPath, key
			return
		}
	}
	b.threads[senderPath] = append(b.threads[senderPath], DispatchThread{Role: role, SessionPath: targetPath, Key: key})
}

func (b *dispatchBook) threadsFrom(senderPath string) []DispatchThread {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.threads[senderPath]) == 0 {
		return nil
	}
	return append([]DispatchThread(nil), b.threads[senderPath]...)
}

type dispatchKey struct{ from, root, role string }

func (b *dispatchBook) get(from, root, role string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[dispatchKey{from, root, role}]
}

func (b *dispatchBook) targets(from string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, m := range []map[dispatchKey]string{b.sessions, b.pending} {
		for k, id := range m {
			if k.from == from {
				out = append(out, id)
			}
		}
	}
	return out
}

func (b *dispatchBook) set(from, root, role, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sessions == nil {
		b.sessions = map[dispatchKey]string{}
	}
	k := dispatchKey{from, root, role}
	b.sessions[k] = id
	delete(b.pending, k)
}

func (b *dispatchBook) getPending(from, root, role string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending[dispatchKey{from, root, role}]
}

func (b *dispatchBook) setPending(from, root, role, id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		b.pending = map[dispatchKey]string{}
	}
	b.pending[dispatchKey{from, root, role}] = id
}

// dispatcherFor is what a pane's controller calls to hand a task to another of
// the user's projects. The controller has already checked the user's switch.
func (h *Hub) dispatcherFor(from *Runtime) control.ProjectDispatcher {
	return func(ctx context.Context, request tool.DispatchRequest) (control.DispatchResult, error) {
		return h.dispatchTo(ctx, from, request)
	}
}

type dispatchSelection struct {
	runtime *Runtime
	session string
	role    string
}

const listedDispatchLimit = 32

func dispatchSenderKey(from *Runtime, sender *control.Controller) string {
	if path := sessionstore.CanonicalSessionPath(sender.SessionPath()); path != "" {
		return "session:" + path
	}
	return "runtime:" + from.ID
}

func sameSessionPath(a, b string) bool {
	return sessionstore.CanonicalSessionPath(strings.TrimSpace(a)) ==
		sessionstore.CanonicalSessionPath(strings.TrimSpace(b))
}

func dispatchOwner(meta sessionstore.BranchMeta, senderPath, opener string) bool {
	if meta.DispatchDepth <= 0 {
		return false
	}
	if senderPath != "" && strings.TrimSpace(meta.DispatchOpenerPath) != "" && sameSessionPath(meta.DispatchOpenerPath, senderPath) {
		return true
	}
	return opener != "" && meta.DispatchOpener == opener && (senderPath == "" || strings.TrimSpace(meta.DispatchOpenerPath) == "")
}

func (h *Hub) dispatchTo(ctx context.Context, from *Runtime, request tool.DispatchRequest) (control.DispatchResult, error) {
	root, err := resolveDispatchProject(request.Project, Workspaces())
	if err != nil {
		return control.DispatchResult{}, err
	}
	sender, ok := from.Server.Controller().(*control.Controller)
	if !ok {
		return control.DispatchResult{}, control.ErrDispatchNotLocal
	}
	senderKey := dispatchSenderKey(from, sender)
	senderPath := sessionstore.CanonicalSessionPath(sender.SessionPath())
	opener := sender.PeerKey()
	role := request.Role

	selection, err := h.selectDispatchTarget(senderKey, senderPath, opener, root, role, strings.TrimSpace(request.Session))
	if err != nil {
		return control.DispatchResult{}, err
	}
	role = selection.role

	// This session's own project opens a second session; the person's answer on
	// the dispatch card allows it, the same as for any other project.
	own := sameFolder(root, sender.WorkspaceRoot())
	// Across projects the user's outgoing answer rules: "never" refuses every
	// dispatch into another project, and "paired" lets through only what this
	// session already has there (a reuse or pending hit), so a fresh pane refuses.
	if cross := !own; cross {
		switch config.LoadForEdit(config.UserConfigPath()).PeersCrossProject() {
		case config.PeersCrossProjectNever:
			return control.DispatchResult{}, projectError(control.ErrDispatchCrossProject, root)
		case config.PeersCrossProjectPaired:
			pending := h.runtimeByID(h.dispatch.getPending(senderKey, root, role)) != nil
			if selection.runtime == nil && selection.session == "" && !pending {
				return control.DispatchResult{}, projectError(control.ErrDispatchCrossProject, root)
			}
		}
	}

	target := selection.runtime
	var secret []byte
	// A reused pane in another project also runs that project's preset; the
	// note must reach the model on the second task, not only the first.
	rebased := !sameFolder(root, sender.WorkspaceRoot())
	if target == nil {
		if sender.TrustOfWorkspace(root) == config.WorkspaceTrustDeclined {
			return control.DispatchResult{}, projectError(control.ErrDispatchUntrusted, root)
		}
		waiting := selection.session == "" && h.runtimeByID(h.dispatch.getPending(senderKey, root, role)) != nil
		if limit := config.LoadForEdit(config.UserConfigPath()).PeersMaxDispatchedSessions(); !waiting && limit > 0 && h.liveDispatched(from) >= limit {
			return control.DispatchResult{}, control.ErrDispatchLimit
		}
		if secret, err = newPairSecret(); err != nil {
			return control.DispatchResult{}, control.NewDispatchFailure(err)
		}
		if target, rebased, err = h.openDispatchSession(ctx, from, sender, root, role, selection.session, secret); err != nil {
			return control.DispatchResult{}, err
		}
	}
	targetCtrl, ok := target.Server.Controller().(*control.Controller)
	if !ok {
		return control.DispatchResult{}, control.ErrDispatchNotLocal
	}
	key := targetCtrl.PeerKey()
	if key == "" {
		return control.DispatchResult{}, control.NewDispatchFailure(errors.New("the new session did not publish itself"))
	}
	// Boot restoration keeps the lineage and depth but cannot carry a secret.
	// Re-pair both sides before the first new message, so a reopened child
	// authenticates as the same dispatch instead of asking its user for a card.
	if !sender.HasDispatchPair(key) || !targetCtrl.HasDispatchPair(opener) {
		if len(secret) == 0 {
			if secret, err = newPairSecret(); err != nil {
				return control.DispatchResult{}, control.NewDispatchFailure(err)
			}
		}
		targetCtrl.MarkOpenedByDispatch(opener, secret, sender.DispatchDepth()+1)
	}
	sender.NoteDispatchedSession(key, secret, role)
	targetCtrl.NotePeerPurpose(role)
	targetPath := targetCtrl.SessionPath()
	if targetPath != "" {
		if err := sessionstore.UpdateBranchMeta(targetPath, false, func(m *sessionstore.BranchMeta) error {
			m.DispatchDepth, m.DispatchOpener, m.DispatchOpenerPath, m.DispatchRole = sender.DispatchDepth()+1, opener, sender.SessionPath(), role
			return nil
		}); err != nil {
			slog.Warn("dispatch: could not record the session's durable lineage", "err", err)
		}
	}
	receipt, err := sender.SendPeerMessage(key, request.Text)
	if err != nil {
		return control.DispatchResult{}, err
	}
	// The record the sidebar's hover card reads: the sender's own path is the
	// key, so the card answers for a session that has no pane open.
	if targetPath != "" {
		h.dispatch.noteThread(sender.SessionPath(), role, targetPath, key)
	}
	h.dispatch.set(senderKey, root, role, target.ID)
	result := control.DispatchResult{Project: root, Key: key, ID: receipt.ID, Role: role, Session: targetPath, CompositionRebased: rebased}
	if rebased {
		if summary := targetCtrl.CompositionSummary(); summary != nil {
			result.Composition = summary.Name
		}
	}
	return result, nil
}

func (h *Hub) selectDispatchTarget(senderKey, senderPath, opener, root, role, session string) (dispatchSelection, error) {
	if session != "" {
		path, err := dispatchSessionPath(root, session)
		if err != nil {
			return dispatchSelection{}, control.NewDispatchFailure(err)
		}
		meta, ok, err := sessionstore.LoadBranchMeta(path)
		if err != nil || !ok || meta.Superseded || !dispatchOwner(meta, senderPath, opener) {
			return dispatchSelection{}, control.NewDispatchFailure(errors.New("that dispatched conversation is not available to this sender; no new session was opened"))
		}
		selectedRole := meta.DispatchRole
		if selectedRole == "" {
			selectedRole = role
		}
		return dispatchSelection{runtime: h.findSession(path), session: path, role: selectedRole}, nil
	}

	if target := h.runtimeByID(h.dispatch.get(senderKey, root, role)); target != nil {
		path := ""
		if c, ok := target.Server.Controller().(*control.Controller); ok {
			path = c.SessionPath()
		}
		return dispatchSelection{runtime: target, session: path, role: role}, nil
	}
	path, storedRole, ok, err := h.storedDispatchTarget(root, senderPath, opener, role)
	if err != nil {
		return dispatchSelection{}, control.NewDispatchFailure(err)
	}
	if !ok {
		return dispatchSelection{role: role}, nil
	}
	return dispatchSelection{runtime: h.findSession(path), session: path, role: storedRole}, nil
}

func (h *Hub) storedDispatchTarget(root, senderPath, opener, role string) (string, string, bool, error) {
	rows, err := sessionstore.ListSessionOrder(SessionDirFor(root))
	if err != nil {
		return "", "", false, err
	}
	var (
		path     string
		bestAt   time.Time
		bestRank string
	)
	for _, row := range rows {
		if row.DispatchDepth <= 0 || row.DispatchRole != role || !dispatchOwner(sessionstore.BranchMeta{
			DispatchDepth: row.DispatchDepth, DispatchOpener: row.DispatchOpener, DispatchOpenerPath: row.DispatchOpenerPath,
		}, senderPath, opener) {
			continue
		}
		// A child whose transcript the user deleted is gone; a fresh task for
		// the same role opens a new child instead of failing forever.
		if info, err := os.Stat(row.Path); err != nil || info.IsDir() {
			continue
		}
		if path == "" || row.CreatedAt.After(bestAt) || row.CreatedAt.Equal(bestAt) && row.Path > bestRank {
			path, bestAt, bestRank = row.Path, row.CreatedAt, row.Path
		}
	}
	return path, role, path != "", nil
}

func dispatchSessionPath(root, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || !filepath.IsAbs(ref) {
		return "", errors.New("the dispatch session reference must be the absolute session path returned by dispatch_to_project or list_peers")
	}
	path := filepath.Clean(ref)
	dir := sessionstore.CanonicalSessionPath(SessionDirFor(root))
	if sessionstore.CanonicalSessionPath(filepath.Dir(path)) != dir {
		return "", errors.New("that dispatch session reference is not in the requested project's session folder")
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return "", errors.New("that dispatched conversation no longer exists; no new session was opened")
	}
	return path, nil
}

// newPairSecret makes the secret one dispatch pairing signs its messages with.
// It lives in the two controllers' memory and is never written to the spool.
func newPairSecret() ([]byte, error) {
	secret := make([]byte, 32)
	_, err := rand.Read(secret)
	return secret, err
}

// openDispatchSession opens a fresh pane in root, reopens the exact resumed
// session, or takes back one an earlier dispatch left waiting for trust. A
// cross-project fresh pane runs the target project's default preset; a reopened
// session keeps its own saved composition. A folder the user declined is never
// opened for someone else's task; an undecided one is trusted by naming.
func (h *Hub) openDispatchSession(ctx context.Context, from *Runtime, sender *control.Controller, root, role, sessionPath string, secret []byte) (*Runtime, bool, error) {
	binding := sender.CompositionBinding()
	rebased := !sameFolder(root, sender.WorkspaceRoot())
	if rebased {
		binding = nil
	}
	open := h.dispatch.open
	if open == nil {
		open = h.openBound
	}
	grant := sender.DispatchGrant()
	senderKey := dispatchSenderKey(from, sender)
	var target *Runtime
	req := OpenRequest{Root: root}
	if sessionPath == "" {
		req.Model = grant.Model
		if rebased {
			req.AgentComposition = "default"
		}
		target = h.runtimeByID(h.dispatch.getPending(senderKey, root, role))
		if target == nil {
			var err error
			if target, err = open(ctx, req, binding); err != nil {
				return nil, rebased, control.NewDispatchFailure(err)
			}
		}
	} else {
		req.SessionPath = sessionPath
		binding = nil
		var err error
		if target, err = open(ctx, req, binding); err != nil {
			return nil, rebased, control.NewDispatchFailure(err)
		}
	}
	ctrl, ok := target.Server.Controller().(*control.Controller)
	if !ok {
		_ = h.Close(target.ID)
		return nil, rebased, control.ErrDispatchNotLocal
	}
	switch ctrl.WorkspaceTrust() {
	case config.WorkspaceTrusted:
	case config.WorkspaceTrustDeclined:
		_ = h.Close(target.ID)
		return nil, rebased, projectError(control.ErrDispatchUntrusted, root)
	default:
		if err := ctrl.DecideWorkspaceTrust(config.WorkspaceTrusted); err != nil {
			h.dispatch.setPending(senderKey, root, role, target.ID)
			return nil, rebased, projectError(control.ErrDispatchAwaitingTrust, root)
		}
	}
	ctrl.AdoptSessionGrant(grant)
	opener := sender.PeerKey()
	depth := sender.DispatchDepth() + 1
	ctrl.MarkOpenedByDispatch(opener, secret, depth)
	ctrl.NotePeerPurpose(role)
	path := sessionPath
	if path == "" {
		path = sessionstore.NewSessionPath(SessionDirFor(root), "dispatch")
		ctrl.SetFreshSessionPath(path)
	} else if !sameSessionPath(ctrl.SessionPath(), path) {
		return nil, rebased, control.NewDispatchFailure(errors.New("the requested dispatched conversation reopened as a different session"))
	}
	if sessionPath == "" && role != "" {
		h.nameDispatchPaneAfterRole(ctrl, root, role)
	}
	return target, rebased, nil
}

// nameDispatchPaneAfterRole writes the role as a dispatched session's title:
// the role is the session's name to the person scanning the sidebar, and an
// explicit title outranks the preview and any automatic fill. Naming is
// decoration, so a failure is logged and the dispatch still delivers.
func (h *Hub) nameDispatchPaneAfterRole(ctrl *control.Controller, root, role string) {
	path := ctrl.SessionPath()
	if err := sessionstore.RenameSession(path, role); err != nil {
		slog.Warn("dispatch: could not name the session after its role", "err", err)
		return
	}
	if err := h.titleCacheFor(SessionDirFor(root)).putExplicit(filepath.Base(path), role); err != nil {
		slog.Warn("dispatch: could not cache the session's role title", "err", err)
	}
	h.treeChanged()
}

// projectError names the project a refusal is about; errors.Is still finds the
// sentinel, which is the identity.
func projectError(sentinel error, root string) error {
	return fmt.Errorf("%w (project %q)", sentinel, filepath.Base(root))
}

// liveDispatched counts the panes from opened for its dispatches that are
// still open. The durable lineage catches panes a restarted host has not yet
// put back into its in-memory role book, and the book still covers a pane
// waiting for its trust answer before it has a session path.
func (h *Hub) liveDispatched(from *Runtime) int {
	sender, ok := from.Server.Controller().(*control.Controller)
	if !ok {
		return 0
	}
	senderKey := dispatchSenderKey(from, sender)
	senderPath := sessionstore.CanonicalSessionPath(sender.SessionPath())
	seen := map[string]bool{}
	for _, id := range h.dispatch.targets(senderKey) {
		if h.runtimeByID(id) != nil {
			seen[id] = true
		}
	}
	for _, rt := range h.localRuntimes() {
		ctrl, ok := rt.Server.Controller().(*control.Controller)
		if !ok {
			continue
		}
		path := ctrl.SessionPath()
		if path == "" {
			continue
		}
		meta, ok, err := sessionstore.LoadBranchMeta(path)
		if err == nil && ok && dispatchOwner(meta, senderPath, sender.PeerKey()) {
			seen[rt.ID] = true
		}
	}
	return len(seen)
}

// dispatchListerFor reads the persisted children of one conversation across
// the user's projects, so a model can recover a child after its window or its
// provider context has gone away.
func (h *Hub) dispatchListerFor(from *Runtime) control.DispatchLister {
	return func(_ context.Context) ([]tool.DispatchedSession, error) {
		sender, ok := from.Server.Controller().(*control.Controller)
		if !ok {
			return nil, control.ErrDispatchNotLocal
		}
		senderPath := sessionstore.CanonicalSessionPath(sender.SessionPath())
		if senderPath == "" {
			return nil, nil
		}
		roots := append([]string{sender.WorkspaceRoot()}, Workspaces()...)
		seenDir := map[string]bool{}
		type listed struct {
			session tool.DispatchedSession
			active  time.Time
		}
		var rows []listed
		for _, root := range roots {
			dir := sessionstore.CanonicalSessionPath(SessionDirFor(root))
			if dir == "" || seenDir[dir] || !dirExists(root) {
				continue
			}
			seenDir[dir] = true
			ordered, err := sessionstore.ListSessionOrder(SessionDirFor(root))
			if err != nil {
				return nil, err
			}
			for _, row := range ordered {
				meta := sessionstore.BranchMeta{
					DispatchDepth: row.DispatchDepth, DispatchOpener: row.DispatchOpener,
					DispatchOpenerPath: row.DispatchOpenerPath,
				}
				if !dispatchOwner(meta, senderPath, sender.PeerKey()) {
					continue
				}
				title := strings.TrimSpace(row.CustomTitle)
				if title == "" {
					title = strings.TrimSpace(row.TopicTitle)
				}
				if title == "" {
					title = strings.TrimSuffix(filepath.Base(row.Path), ".jsonl")
				}
				busy := false
				if rt := h.findSession(row.Path); rt != nil {
					if ctrl, ok := rt.Server.Controller().(*control.Controller); ok {
						busy = ctrl.Running()
					}
				}
				rows = append(rows, listed{
					session: tool.DispatchedSession{
						Session: row.Path, Project: root, Title: title, Role: row.DispatchRole, Busy: busy, Archived: row.Archived,
					},
					active: row.LastActivityAt,
				})
			}
		}
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].active.Equal(rows[j].active) {
				return rows[i].session.Session > rows[j].session.Session
			}
			return rows[i].active.After(rows[j].active)
		})
		if len(rows) > listedDispatchLimit {
			rows = rows[:listedDispatchLimit]
		}
		out := make([]tool.DispatchedSession, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.session)
		}
		return out, nil
	}
}

func (h *Hub) runtimeByID(id string) *Runtime {
	if id == "" {
		return nil
	}
	for _, rt := range h.localRuntimes() {
		if rt.ID == id {
			return rt
		}
	}
	return nil
}

// resolveDispatchProject maps what the model wrote onto one of the user's own
// projects: an exact path, else a folder name. Two projects with one name, or
// none, is refused; a folder outside the list never resolves.
func resolveDispatchProject(name string, projects []string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", control.ErrDispatchUnknownProject
	}
	if filepath.IsAbs(name) {
		want := filepath.Clean(name)
		for _, p := range projects {
			if filepath.Clean(p) == want && dirExists(p) {
				return p, nil
			}
		}
		return "", control.ErrDispatchUnknownProject
	}
	var found []string
	for _, p := range projects {
		if strings.EqualFold(filepath.Base(p), name) && dirExists(p) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 0:
		return "", control.ErrDispatchUnknownProject
	case 1:
		return found[0], nil
	}
	return "", control.ErrDispatchAmbiguous
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
