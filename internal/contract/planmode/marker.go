package planmode

import "strings"

// HasMarkerPrefix reports whether text opens with the plan-mode instruction
// block, current or superseded. The host writes that block as a prefix on every
// turn it composes while planning, so a stored turn carrying it records a
// planning run rather than quoting one.
func HasMarkerPrefix(text string) bool {
	if strings.HasPrefix(text, Marker) {
		return true
	}
	for _, prior := range Superseded {
		if strings.HasPrefix(text, prior) {
			return true
		}
	}
	return false
}
