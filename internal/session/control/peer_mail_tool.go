package control

import (
	"errors"
	"fmt"
	"strings"

	"reasonix/internal/contract/config"
	"reasonix/internal/contract/settings"
	"reasonix/internal/contract/tool"
)

// peerDirectory is the controller as the peer tools see it. A refusal reaches
// the model as its identity first, so it can tell "no such session" from "slow
// down" without reading a sentence.
type peerDirectory struct{ c *Controller }

func (d peerDirectory) Peers() []tool.PeerView {
	var out []tool.PeerView
	for _, p := range d.c.Peers() {
		out = append(out, tool.PeerView{Key: p.Key, Title: p.Title, Project: p.Project, Busy: p.Busy, Purpose: p.Purpose})
	}
	return out
}

func (d peerDirectory) SendPeerMessage(to, text, replyTo string) (tool.PeerReceipt, error) {
	r, err := d.c.sendPeerMessage(to, text, replyTo)
	if err != nil {
		return tool.PeerReceipt{}, fmt.Errorf("%s: %w", peerErrorCode(err), err)
	}
	return tool.PeerReceipt{ID: r.ID, To: tool.PeerView{Key: r.To.Key, Title: r.To.Title, Project: r.To.Project}}, nil
}

func (d peerDirectory) PeerMessageState(id string) (tool.PeerMessageState, bool) {
	st, ok := d.c.PeerMessageState(id)
	return tool.PeerMessageState{State: st.State, Reply: st.Reply}, ok
}

// fmtPeerError is the refusal a peer tool reports: the error's identity, and
// the setting whose change would lift it where one would.
func fmtPeerError(err error) error {
	code := peerErrorCode(err)
	return tool.Refusal{Code: code, Message: err.Error(), Detail: peerErrorDetail(err, code), Remedy: peerRemedy(code)}
}

// peerErrorDetail is the cause a {detail} message shows. A typed cause owns it;
// only the catch-all send failure falls back to its whole sentence, because no
// sentinel owns a cause there.
func peerErrorDetail(err error, code string) string {
	var detail tool.RefusalDetail
	if errors.As(err, &detail) {
		if d := strings.TrimSpace(detail.RefusalDetail()); d != "" {
			return d
		}
	}
	if code == "peer.send_failed" {
		return strings.TrimSpace(err.Error())
	}
	return ""
}

// peerRemedy points at the switch a refusal names: messages between sessions
// when they are off, else the dispatch switch.
func peerRemedy(code string) *tool.Remedy {
	switch code {
	case "peer.disabled":
		return settings.RemedyFor("peers.enabled", true)
	case "dispatch.disabled":
		if !config.UserPeers().Enabled {
			return settings.RemedyFor("peers.enabled", true)
		}
		return settings.RemedyFor("peers.dispatch", true)
	}
	return nil
}

func peerErrorCode(err error) string {
	for code, sentinel := range map[string]error{
		"peer.disabled": ErrPeersDisabled, "peer.not_found": ErrPeerNotFound, "peer.ambiguous": ErrPeerAmbiguous,
		"peer.self": ErrPeerSelf, "peer.refused": ErrPeerRefused, "peer.rate_limited": ErrPeerRateLimited,
		"peer.empty": ErrPeerEmpty, "peer.too_large": ErrPeerTooLarge, "peer.hop_limit": ErrPeerHopLimit,
		"dispatch.disabled": ErrDispatchDisabled, "dispatch.unavailable": ErrDispatchUnavailable, "dispatch.not_local": ErrDispatchNotLocal, "dispatch.unknown_project": ErrDispatchUnknownProject,
		"dispatch.ambiguous": ErrDispatchAmbiguous, "dispatch.nested": ErrDispatchNested,
		"dispatch.untrusted": ErrDispatchUntrusted, "dispatch.awaiting_trust": ErrDispatchAwaitingTrust, "dispatch.same_project": ErrDispatchSameProject, "dispatch.failed": ErrDispatchFailed, "dispatch.limit": ErrDispatchLimit,
		"open_projects.empty": ErrOpenProjectsEmpty, "open_projects.too_many": ErrOpenProjectsTooMany, "open_projects.relative": ErrOpenProjectsRelative,
		"open_projects.declined": ErrOpenProjectsDeclined, "open_projects.no_answer": ErrOpenProjectsNoAnswer, "open_projects.plan_mode": ErrOpenProjectsPlan,
	} {
		if errors.Is(err, sentinel) {
			return code
		}
	}
	return "peer.send_failed"
}
