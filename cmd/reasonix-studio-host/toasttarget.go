package main

import (
	"encoding/base64"
	"encoding/json"
	"sync"

	"reasonix/internal/frontend/serve"
)

// toastTarget is what a clicked notification opens: the pane whose turn ended,
// and the transcript behind it for when that pane has since closed.
type toastTarget struct {
	Runtime string `json:"runtime"`
	Session string `json:"session,omitempty"`
}

// paneTargets maps each open pane's event stream to the conversation its
// notifications are about. The stream is the key because it is the only handle
// the sink decorator holds before the hub has named the runtime.
type paneTargets struct {
	mu     sync.RWMutex
	bySink map[string]*serve.Runtime
}

func newPaneTargets() *paneTargets {
	return &paneTargets{bySink: map[string]*serve.Runtime{}}
}

func (p *paneTargets) open(rt *serve.Runtime) {
	if rt == nil || rt.Events == nil {
		return
	}
	p.mu.Lock()
	p.bySink[paneKey(rt.Events)] = rt
	p.mu.Unlock()
}

func (p *paneTargets) close(rt *serve.Runtime) {
	if rt == nil || rt.Events == nil {
		return
	}
	p.mu.Lock()
	delete(p.bySink, paneKey(rt.Events))
	p.mu.Unlock()
}

// of returns the resolver a pane's notification sink asks for every message.
func (p *paneTargets) of(sink any) func() string {
	key := paneKey(sink)
	return func() string { return p.encode(key) }
}

// encode answers at send time rather than at open: a pane's transcript path is
// minted by its first turn, after the sink was decorated.
func (p *paneTargets) encode(sinkKey string) string {
	p.mu.RLock()
	rt := p.bySink[sinkKey]
	p.mu.RUnlock()
	if rt == nil {
		return ""
	}
	target := toastTarget{Runtime: rt.ID}
	if rt.Server != nil {
		target.Session = rt.Server.Controller().SessionPath()
	}
	// A toast launch argument is spliced into XML, where a JSON quote would end
	// the attribute; one opaque token carries it instead.
	body, err := json.Marshal(target)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(body)
}
