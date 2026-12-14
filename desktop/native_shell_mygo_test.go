//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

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

func TestNativeShellSidebarButtonCenter(t *testing.T) {
	shell := newNativeShell()
	shell.state.Set(nativeSnapshot{Ready: true})
	view := ui.NewTester(shell.view, 1280, 820)
	view.SetTitleBar(ui.TitleBar{Height: 52, Left: 70, Bottom: 33, ControlsLeft: 16})
	for _, label := range []string{"Collapse sidebar", "Expand sidebar"} {
		button, ok := view.Find(label)
		if !ok || button.Y+button.H/2 != 26 || button.X < 70 {
			t.Fatalf("%s: button %+v must align with the traffic lights", label, button)
		}
		shell.sidebar.Set(false)
		view.Frame()
	}
}
