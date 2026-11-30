package notify

import (
	"strings"
	"unicode"

	"reasonix/internal/base/i18n"
	"reasonix/internal/contract/config"
	"reasonix/internal/contract/event"
)

// Message is the user-visible payload sent to the platform notifier.
type Message struct {
	Title string
	Body  string
	// Target names what a click should open. Opaque to this package and the
	// platform: only the host that set it can read it, and it is never shown.
	Target string
}

// Sender delivers a notification without taking ownership of event routing.
type Sender interface {
	Send(Message) error
}

// Chimer is a Sender that can also play a short audible cue by itself, so the
// sound does not depend on the system's notification settings (focus modes mute
// the toast and its sound together).
type Chimer interface {
	Chime() error
}

// Sink forwards every event to inner and mirrors configured attention events to
// sender. It holds the setting rather than a copy of it, so a runtime built
// while notifications were off still delivers once they are turned on.
type Sink struct {
	event.AuditForwarder
	inner  event.Sink
	sender Sender
	say    i18n.Messages
	set    *Settings
	phone  *Phone
	target func() string
	// answer is the latest complete answer of the turn in progress, carried to
	// its TurnDone so the notification can quote what finished.
	answer string
}

// NewSink wraps an existing event sink with best-effort notification delivery.
func NewSink(inner event.Sink, sender Sender, say i18n.Messages, set *Settings) *Sink {
	return &Sink{AuditForwarder: event.AuditForwarder{Inner: inner}, inner: inner, sender: sender, say: say, set: set}
}

// WithPhone makes the sink also report the events a phone is told about, under
// the settings' phone switches.
func (s *Sink) WithPhone(p *Phone) *Sink {
	s.phone = p
	return s
}

// WithTarget makes every message this sink sends name what a click should open.
// It is asked per message because a pane's transcript path appears after its
// first turn.
func (s *Sink) WithTarget(target func() string) *Sink {
	s.target = target
	return s
}

// Emit preserves the underlying event stream before attempting notification side effects.
func (s *Sink) Emit(e event.Event) {
	if s.inner != nil {
		s.inner.Emit(e)
	}
	s.observe(e)
	cfg := s.set.Load()
	if msg, ok := message(s.say, cfg, e, s.answer); ok {
		if s.target != nil {
			msg.Target = s.target()
		}
		announce(s.sender, cfg, msg)
	}
	if e.Kind == event.TurnDone {
		s.answer = ""
	}
	s.phone.Event(cfg, e)
}

// observe keeps the turn's latest answer, which is what a finished-turn toast
// quotes. A turn that said nothing new falls back to the plain body.
func (s *Sink) observe(e event.Event) {
	switch e.Kind {
	case event.TurnStarted:
		s.answer = ""
	case event.Message:
		if text := strings.TrimSpace(e.Text); text != "" {
			s.answer = text
		}
	}
}

// SendEvent applies the same notification rules for paths that do not emit through Sink.
func SendEvent(sender Sender, say i18n.Messages, cfg config.NotificationsConfig, e event.Event) {
	if msg, ok := message(say, cfg, e, ""); ok {
		announce(sender, cfg, msg)
	}
}

// announce delivers one already-chosen message under the two master switches:
// the toast under Enabled, the chime under Sound.
func announce(sender Sender, cfg config.NotificationsConfig, msg Message) {
	if sender == nil {
		return
	}
	if cfg.Enabled {
		if err := sender.Send(msg); err != nil {
			sendFailed(err)
		}
	}
	if cfg.Sound {
		if c, ok := sender.(Chimer); ok {
			_ = c.Chime()
		}
	}
}

// A notification is the one thing this process says outside its own window, so
// it says it in the language the window is set to rather than the kernel's log
// English.
func message(say i18n.Messages, cfg config.NotificationsConfig, e event.Event, answer string) (Message, bool) {
	switch e.Kind {
	case event.TurnDone:
		if cfg.TurnDone {
			if e.Err != nil {
				return Message{Title: say.NotifyTitle, Body: say.NotifyTurnFailed}, true
			}
			if brief := excerpt(answer); brief != "" {
				return Message{Title: say.NotifyTurnDone, Body: brief}, true
			}
			return Message{Title: say.NotifyTitle, Body: say.NotifyTurnDone}, true
		}
	case event.ApprovalRequest:
		if cfg.ApprovalRequest {
			return Message{Title: say.NotifyTitle, Body: say.NotifyApproval}, true
		}
	case event.AskRequest:
		if cfg.AskRequest {
			return Message{Title: say.NotifyTitle, Body: say.NotifyAsk}, true
		}
	}
	return Message{}, false
}

// excerptLimit is how much of an answer a toast carries: enough to tell two
// conversations apart, short enough to stay one line on every platform.
const excerptLimit = 120

// excerpt is the answer's first non-empty line, spacing collapsed and cut to
// fit. The toast template splices the body into CDATA unescaped, so text that
// would end it early or that XML refuses is removed here.
func excerpt(text string) string {
	text = strings.ReplaceAll(text, "]]>", "]] >")
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.Join(strings.Fields(line), " "))
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > excerptLimit {
			return string(runes[:excerptLimit]) + "…"
		}
		return line
	}
	return ""
}
