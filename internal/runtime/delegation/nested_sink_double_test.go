package delegation

import "testing"

// A child's tool id must be namespaced once, even when two layers name it: the
// doubled prefix would stop a frontend's dispatch-to-result matching from
// finding the call it belongs to.
func TestNamespaceToolIDIsIdempotent(t *testing.T) {
	once := namespaceToolID("call-1/0", "tool-a")
	if once != "call-1/0/tool-a" {
		t.Fatalf("namespaced id = %q", once)
	}
	twice := namespaceToolID("call-1/0", namespaceToolID("call-1/0", "tool-a"))
	if twice != once {
		t.Fatalf("re-namespacing changed the id: %q -> %q", once, twice)
	}
	if got := namespaceToolID("", "tool-a"); got != "tool-a" {
		t.Fatalf("an empty parent rewrote the id: %q", got)
	}
}
