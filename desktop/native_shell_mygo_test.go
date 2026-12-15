//go:build slate_desktop && embed_web && slate_mygo && (darwin || linux || windows)

package desktop

import (
	"testing"
	"time"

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

func TestNativeSidebarSlides(t *testing.T) {
	shell := newNativeShell()
	shell.state.Set(nativeSnapshot{Ready: true})
	view := ui.NewTester(shell.view, 1280, 820)
	start, ok := view.Find("Chat")
	if !ok {
		t.Fatal("missing chat menu")
	}
	shell.sidebar.Set(false)
	view.Frame()
	view.Advance(95 * time.Millisecond)
	middle, ok := view.Find("Chat")
	if !ok || middle.X >= start.X || middle.X <= start.X-nativeSidebarWidth || middle.W != start.W {
		t.Fatalf("menu must slide without squeezing: start=%+v mid=%+v found=%v", start, middle, ok)
	}
	view.Advance(250 * time.Millisecond)
	if _, ok := view.Find("Chat"); ok {
		t.Fatal("hidden sidebar still reachable")
	}
	shell.sidebar.Set(true)
	view.Frame()
	view.Advance(250 * time.Millisecond)
	if end, ok := view.Find("Chat"); !ok || end != start {
		t.Fatalf("sidebar did not return: %+v -> %+v", start, end)
	}
}

func TestNativeTitleBarFollowsCardOverlay(t *testing.T) {
	shell := newNativeShell()
	state := nativeSnapshot{Ready: true}
	shell.state.Set(state)
	view := ui.NewTester(shell.view, 960, 700)
	view.SetDark(true)
	view.Frame()
	for _, depth := range []int{0, 1, 2, 1, 0} {
		state.ModalDepth = depth
		shell.state.Set(state)
		view.Frame()
		view.Advance(350 * time.Millisecond)
		frame := view.Image()
		want := []uint8{24, 17, 12}[depth]
		if got := frame.RGBAAt(600, 20).R; got != want {
			t.Errorf("depth %d titlebar got %d want %d", depth, got, want)
		}
	}
}

func TestNativeCardKeepsChromeAndSettingsShadesSeam(t *testing.T) {
	for _, dark := range []bool{false, true} {
		shell := newNativeShell()
		state := nativeSnapshot{Ready: true, Dispatch: nativeDispatch{Available: true, CanStart: true}}
		shell.state.Set(state)
		view := ui.NewTester(shell.view, 960, 700)
		view.SetDark(dark)
		view.Frame()
		toggle, ok := view.Find("Agent dispatch")
		settings, found := view.Find("Settings")
		if !ok || !found || toggle.Y >= settings.Y || toggle.X >= nativeSidebarWidth {
			t.Fatalf("dispatch must sit above settings: %+v %+v", toggle, settings)
		}
		start := view.Image()
		state.CardOpen = true
		shell.state.Set(state)
		view.Frame()
		view.Advance(350 * time.Millisecond)
		if !state.modalOpen() || start.RGBAAt(600, 20) != view.Image().RGBAAt(600, 20) {
			t.Fatal("card must block native navigation without tinting the title bar")
		}
		state.CardOpen = false
		state.SettingsOpen = true
		shell.state.Set(state)
		view.Frame()
		view.Advance(350 * time.Millisecond)
		frame := view.Image()
		if got, want := frame.RGBAAt(nativeSidebarWidth, 300), frame.RGBAAt(nativeSidebarWidth, 20); got != want {
			t.Errorf("dark=%t: sidebar seam %v, title seam %v", dark, got, want)
		}
	}
}

func TestNativeProjectDrag(t *testing.T) {
	shell := newNativeShell()
	data := nativeSnapshot{Ready: true, BoardID: 2, Boards: []nativeBoard{{ID: 1, Name: "Alpha"}, {ID: 2, Name: "Beta"}, {ID: 3, Name: "Gamma"}}}
	var moves [][2]int64
	view := ui.NewTester(func() {
		shell.projectList(data, func(from, to int64) { moves = append(moves, [2]int64{from, to}) })
	}, 224, 400)
	for _, pair := range [][2]string{{"Gamma", "Alpha"}, {"Alpha", "Beta"}, {"Beta", "Beta"}} {
		from, ok := view.Find(pair[0])
		to, found := view.Find(pair[1])
		if !ok || !found {
			t.Fatal("missing project")
		}
		view.Drag(from.Center(), to.Center())
	}
	if len(moves) != 2 || moves[0] != [2]int64{3, 1} || moves[1] != [2]int64{1, 2} {
		t.Fatalf("unexpected moves: %v", moves)
	}
}
