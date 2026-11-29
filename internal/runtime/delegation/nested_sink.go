package delegation

import "strings"

// namespaceToolID puts id under parentID, once. The empty-parent case and the
// already-namespaced case return id unchanged, so a child's own id keeps its
// shape while a nested call is distinguishable from a top-level one with the
// same id — which is what a frontend's dispatch-to-result matching keys on.
func namespaceToolID(parentID, id string) string {
	if parentID == "" || strings.HasPrefix(id, parentID+"/") {
		return id
	}
	return parentID + "/" + id
}
