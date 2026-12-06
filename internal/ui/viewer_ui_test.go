package ui

import (
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func openViewer(t *testing.T, data string) *testApp {
	t.Helper()
	ta := startTestApp(t, config.Default())
	ta.a.app.QueueUpdateDraw(func() { ta.a.showViewer("x.txt", []byte(data), false) })
	ta.waitFor("the viewer", func() bool { return ta.hasModal("view") })
	return ta
}

func TestViewerSearchHexAndWrap(t *testing.T) {
	ta := openViewer(t, "alpha\nBeta beta\ngamma\n")
	ta.key(tcell.KeyF7)
	if !ta.hasModal("viewsearch") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	ta.typeText("beta")
	ta.key(tcell.KeyEnter)
	ta.waitFor("two matches in the title", func() bool {
		_, _, ok := findAbove(ta, "match 1 of 2")
		return ok
	})
	ta.typeText("n")
	ta.waitFor("the second match", func() bool {
		_, _, ok := findAbove(ta, "match 2 of 2")
		return ok
	})
	ta.key(tcell.KeyF4)
	ta.waitFor("the hex view", func() bool {
		_, _, ok := findAbove(ta, "(hex)")
		return ok
	})
	ta.key(tcell.KeyEscape)
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v", ta.modalNames())
	}
}
