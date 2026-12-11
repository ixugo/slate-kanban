//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import "testing"

func TestNativeShellSnapshotSequence(t *testing.T) {
	a := &nativeShell{}
	for _, test := range []struct {
		seq    int64
		accept bool
	}{
		{1, true}, {3, true}, {2, false}, {3, false}, {4, true},
	} {
		if got := a.acceptSequence(test.seq); got != test.accept {
			t.Fatalf("sequence %d accepted=%t; want %t", test.seq, got, test.accept)
		}
	}
}
