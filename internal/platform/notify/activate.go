package notify

import "sync/atomic"

var onActivate atomic.Pointer[func(target string)]

// allowForeground is the platform's hook for passing on the right to take the
// foreground, which a click grants to this process and not to the shell.
var allowForeground = func() {}

// OnActivate runs fn with the target the clicked notification carried — empty
// when it carried none. Only platforms whose notifications call back into the
// sender ever fire it.
func OnActivate(fn func(target string)) { onActivate.Store(&fn) }

// activated is the platform sender's way of reporting a click.
func activated(target string) {
	allowForeground()
	if fn := onActivate.Load(); fn != nil {
		(*fn)(target)
	}
}

var onSendFailure atomic.Pointer[func(error)]

// OnSendFailure runs fn with the error of a notification that could not be
// delivered; nil stops reporting.
func OnSendFailure(fn func(error)) {
	if fn == nil {
		onSendFailure.Store(nil)
		return
	}
	onSendFailure.Store(&fn)
}

func sendFailed(err error) {
	if fn := onSendFailure.Load(); fn != nil {
		(*fn)(err)
	}
}
