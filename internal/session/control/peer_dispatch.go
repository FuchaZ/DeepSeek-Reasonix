package control

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"reasonix/internal/contract/config"
	"reasonix/internal/contract/tool"
	"reasonix/internal/state/peermail"
	"reasonix/internal/state/sessionstore"
)

// Each is an identity the dispatch tool reports; none is matched by its words.
var (
	ErrDispatchDisabled       = errors.New(`"Let the model hand a task to another session" is disabled (Settings > Agent behavior > Messages between sessions, which also needs "enabled"; [peers] dispatch in the user config)`)
	ErrDispatchUnavailable    = errors.New("this session has no window to open another session in (it is a terminal or protocol session): open the project in Reasonix Studio or the web UI to dispatch from it")
	ErrDispatchNotLocal       = errors.New("this pane is not one of this machine's own sessions (it is driven over SSH or by another window), so it cannot open a session here")
	ErrDispatchUnknownProject = errors.New("no project of yours answers to that name")
	ErrDispatchAmbiguous      = errors.New("more than one project answers to that name")
	ErrDispatchNested         = errors.New("this session is as many dispatches deep as your ceiling allows (peers.max_dispatch_depth in the user config; 0 removes it)")
	ErrDispatchUntrusted      = errors.New("the user declined to trust that project, so no task is sent there; they can change it by opening the project in a window and trusting it")
	ErrDispatchAwaitingTrust  = errors.New("the user has not yet answered whether to trust that project; its window is open and shows the question, and your task was not sent (do not retry in a loop: ask the user to answer it there, then dispatch again)")
	ErrDispatchSameProject    = errors.New("that is this session's own project: no other window is needed, do the work here or use a sub-agent")
	ErrDispatchCrossProject   = errors.New("the user's cross-project dispatch setting refuses that task (peers.cross_project in the user config): handing a task to another of their projects is limited to panes of yours already open there, or is off entirely")
	ErrDispatchFailed         = errors.New("could not open a session in that project")
	ErrDispatchLimit          = errors.New("this session already has as many dispatched sessions open as your ceiling allows (peers.max_dispatched_sessions)")
)

// DispatchFailure pairs the dispatch sentinel with the cause that explains it:
// errors.Is still finds the identity, and the person's card reads the cause.
type DispatchFailure struct{ Cause error }

func (e *DispatchFailure) Error() string         { return ErrDispatchFailed.Error() + ": " + e.Cause.Error() }
func (e *DispatchFailure) Unwrap() error         { return ErrDispatchFailed }
func (e *DispatchFailure) RefusalDetail() string { return e.Cause.Error() }

// NewDispatchFailure wraps the cause a dispatch could not open its session.
func NewDispatchFailure(cause error) error { return &DispatchFailure{Cause: cause} }

// DispatchResult is what a dispatch hands back: where the task went.
type DispatchResult struct {
	Project string
	Key     string
	ID      string
	Role    string
	// Session is the durable conversation a later dispatch can continue.
	Session string
	// Composition names the receiving session's preset when it was rebased.
	Composition string
	// CompositionRebased says the receiving session runs the target's default preset.
	CompositionRebased bool
}

// ProjectDispatcher opens, or reuses, a session in another project of the user
// and writes the task into it. The host that owns the panes supplies it. A
// non-empty role is the caller's name for the job, and the host keeps one
// session per role rather than one per project.
type ProjectDispatcher func(ctx context.Context, request tool.DispatchRequest) (DispatchResult, error)

// DispatchLister reads the durable conversations this session dispatched,
// including those whose windows are no longer open.
type DispatchLister func(ctx context.Context) ([]tool.DispatchedSession, error)

// dispatchState is the controller's side of cross-project dispatch.
type dispatchState struct {
	hook    atomic.Pointer[ProjectDispatcher]
	lister  atomic.Pointer[DispatchLister]
	opener  atomic.Pointer[ProjectOpener]
	session atomic.Pointer[dispatchSession]
}

type dispatchSession struct {
	// mu guards the relation: a partner is a session this one opened or the one
	// that opened it, paired by a secret the host keeps in memory. The spool only
	// carries messages; who sent one is proved with the secret, never believed.
	mu     sync.Mutex
	opened bool
	depth  int
	// purpose is the role a dispatch opened this session to do. It is what the
	// session says about itself to a caller choosing a recipient, so it rides
	// the live record rather than any message.
	purpose string
	pairs   map[string]*dispatchPair
}

// dispatchWindow is how many accepted sequence numbers a pairing remembers; one
// older than the newest by more than this is refused unseen.
const dispatchWindow = 4096

// dispatchPair is one pairing: the secret, the next number to sign with, and the
// numbers taken from the partner. It lives as long as the secret does, in memory
// only, so a message copied out of the spool cannot be replayed into this pairing
// however many others have been read since.
type dispatchPair struct {
	secret []byte
	// opener is true for the session that opened this one: the partner this
	// session answers on its own, and the only one, so a reply never starts a
	// reply of its own.
	opener bool
	sent   uint64
	// role is the name the sender opened the partner under, empty for a pair
	// that was not a dispatch. Kept here, on the sender, so the thread rows
	// keep their name after the partner's pane has closed.
	role  string
	seen  map[uint64]bool
	floor uint64
}

// accept records seq as taken, or refuses it when it was taken or has aged out.
func (p *dispatchPair) accept(seq uint64) bool {
	if seq == 0 || seq <= p.floor || p.seen[seq] {
		return false
	}
	if p.seen == nil {
		p.seen = map[uint64]bool{}
	}
	p.seen[seq] = true
	if len(p.seen) > dispatchWindow {
		var newest uint64
		for n := range p.seen {
			newest = max(newest, n)
		}
		p.floor = newest - dispatchWindow
		for n := range p.seen {
			if n <= p.floor {
				delete(p.seen, n)
			}
		}
	}
	return true
}

// SetProjectDispatcher gives the dispatch tool somewhere to go; a controller
// without one (a terminal session, a test) answers ErrDispatchUnavailable.
func (c *Controller) SetProjectDispatcher(d ProjectDispatcher) {
	if d == nil {
		c.dispatch.hook.Store(nil)
		return
	}
	c.dispatch.hook.Store(&d)
}

// MarkOpenedByDispatch records that the session filed under parent opened this
// one to hand it a task, with the secret the host made for the pair.
func (c *Controller) MarkOpenedByDispatch(parent string, secret []byte, depth int) {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opened, d.depth = true, depth
	d.rememberPairLocked(parent, secret, true)
}

// restoreDispatchOrigin gives a reopened session back the depth it was opened
// at. Pairing secrets are memory-only, so only the ceiling is restored; a live
// replacement has already carried its state and is left alone.
func (c *Controller) restoreDispatchOrigin(path string) {
	if path == "" {
		return
	}
	state := c.dispatch.sessionState()
	state.mu.Lock()
	opened := state.opened
	state.mu.Unlock()
	if opened {
		return
	}
	meta, ok, err := sessionstore.LoadBranchMeta(path)
	if err != nil || !ok || meta.DispatchDepth <= 0 {
		return
	}
	c.MarkOpenedByDispatch(meta.DispatchOpener, nil, meta.DispatchDepth)
}

// OpenedByDispatch reports whether MarkOpenedByDispatch was called.
func (c *Controller) OpenedByDispatch() bool {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.opened
}

// DispatchDepth is how many dispatches deep this session is: 0 for one the user
// opened, one more than its opener's for one a dispatch opened.
func (c *Controller) DispatchDepth() int {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.depth
}

// NotePeerPurpose records the role a dispatch opened this session to do, so the
// session can say it on its live record. An empty purpose clears it.
func (c *Controller) NotePeerPurpose(purpose string) {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.purpose = peerAttribute(purpose)
}

// PeerPurpose is the role this session was opened under, empty for one the
// person opened.
func (c *Controller) PeerPurpose() string {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.purpose
}

// NoteDispatchedSession records a session this one opened for a task: the
// secret the host made for the pair and the role the session was opened under.
func (c *Controller) NoteDispatchedSession(child string, secret []byte, role string) {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rememberPairLocked(child, secret, false)
	if d.pairs[child] != nil {
		d.pairs[child].role = role
	}
}

// HasDispatchPair reports whether this controller still holds the in-memory
// secret that lets it exchange signed dispatch messages with peer.
func (c *Controller) HasDispatchPair(peer string) bool {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pairs[peer] != nil
}

// DispatchRoles names, by peer key, the role each of this session's dispatches
// was opened under. The sender's own memory is the record: a partner whose
// pane closed still reads its name, which a live-runtime walk cannot say.
func (c *Controller) DispatchRoles() map[string]string {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]string{}
	for key, pair := range d.pairs {
		if !pair.opener && pair.role != "" {
			out[key] = pair.role
		}
	}
	return out
}

func (d *dispatchSession) rememberPairLocked(key string, secret []byte, opener bool) {
	if key == "" || len(secret) == 0 {
		return
	}
	if d.pairs == nil {
		d.pairs = map[string]*dispatchPair{}
	}
	d.pairs[key] = &dispatchPair{secret: append([]byte(nil), secret...), opener: opener}
}

// signDispatch numbers and signs a message to a dispatch partner, and leaves it
// alone when the target is not one.
func (c *Controller) signDispatch(m *peermail.Message) {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	pair := d.pairs[m.To.SessionID]
	if pair == nil {
		return
	}
	pair.sent++
	m.Seq = pair.sent
	m.Proof = peermail.Proof(pair.secret, *m)
}

// dispatchPartner reports whether the message proves it came from a session this
// one dispatched to or was dispatched by, and that it is the first time it is
// taken: a proof is valid once per sequence number.
func (c *Controller) dispatchPartner(m peermail.Message) bool {
	d := c.dispatch.sessionState()
	d.mu.Lock()
	defer d.mu.Unlock()
	pair := d.pairs[m.From.SessionID]
	return pair != nil && peermail.ProofValid(pair.secret, m) && pair.accept(m.Seq)
}

// PeerKey is the address other sessions write to this one at, empty until the
// session has a file.
func (c *Controller) PeerKey() string {
	p := c.peers
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.key
}

// TrustOfWorkspace is the user's recorded answer about another project's folder;
// an unreadable record is undecided.
func (c *Controller) TrustOfWorkspace(root string) config.WorkspaceTrust {
	trust, _ := config.NewProjectGrantStore(c.posture.Home).Trust(root)
	return trust
}

// DispatchToProject hands a task to a session in one of the user's projects,
// its own included: the dispatch card is the gate, not a same-project rule.
func (c *Controller) DispatchToProject(ctx context.Context, project, text, role string) (DispatchResult, error) {
	return c.DispatchSession(ctx, tool.DispatchRequest{Project: project, Text: text, Role: role})
}

// DispatchSession hands a task to a project, continuing an exact Session when
// one is named and otherwise reusing the sender's durable role there.
func (c *Controller) DispatchSession(ctx context.Context, request tool.DispatchRequest) (DispatchResult, error) {
	cfg := config.LoadForEdit(config.UserConfigPath())
	if !cfg.PeersDispatch() {
		return DispatchResult{}, ErrDispatchDisabled
	}
	if limit := cfg.PeersMaxDispatchDepth(); limit > 0 && c.DispatchDepth() >= limit {
		return DispatchResult{}, ErrDispatchNested
	}
	hook := c.dispatch.hook.Load()
	if hook == nil {
		return DispatchResult{}, ErrDispatchUnavailable
	}
	return (*hook)(ctx, request)
}

// SetDispatchLister gives the peer listing access to this host's durable
// dispatch records. A session without one still lists live peer sessions.
func (c *Controller) SetDispatchLister(lister DispatchLister) {
	if lister == nil {
		c.dispatch.lister.Store(nil)
		return
	}
	c.dispatch.lister.Store(&lister)
}

// DispatchedSessions lists this conversation's durable children when a host
// can read them.
func (c *Controller) DispatchedSessions(ctx context.Context) ([]tool.DispatchedSession, error) {
	lister := c.dispatch.lister.Load()
	if lister == nil {
		return nil, nil
	}
	return (*lister)(ctx)
}

func (d peerDirectory) DispatchToProject(ctx context.Context, request tool.DispatchRequest) (tool.DispatchReceipt, error) {
	r, err := d.c.DispatchSession(ctx, request)
	if err != nil {
		return tool.DispatchReceipt{}, fmtPeerError(err)
	}
	return tool.DispatchReceipt{Project: r.Project, Key: r.Key, ID: r.ID, Role: r.Role, Session: r.Session, Composition: r.Composition, CompositionRebased: r.CompositionRebased}, nil
}

func (d peerDirectory) DispatchedSessions(ctx context.Context) ([]tool.DispatchedSession, error) {
	return d.c.DispatchedSessions(ctx)
}

// RefreshPeers reads this session's spool now rather than at the next tick, so
// a message just sent to it can be seen at once.
func (c *Controller) RefreshPeers() { c.peerIngest() }
