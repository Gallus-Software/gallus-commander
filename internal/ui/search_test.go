package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func TestCtrlFSearchesAndEnterShowsTheHit(t *testing.T) {
	ta := startTestApp(t, config.Default())
	deep := filepath.Join(ta.dir, "one", "two")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deep, "needle.cfg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlF)
	if !ta.hasModal("search") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	ta.typeText("needle")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the result list with the hit", func() bool {
		if !ta.hasModal("searchresults") {
			return false
		}
		_, _, ok := findAbove(ta, "two"+string(filepath.Separator)+"needle.cfg")
		return ok
	})
	ta.key(tcell.KeyEnter)
	ta.waitFor("the panel at the hit", func() bool {
		_, path, names := ta.panelState(0)
		if path != deep {
			return false
		}
		for _, n := range names {
			if n == "needle.cfg" {
				return true
			}
		}
		return false
	})
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v", ta.modalNames())
	}
	if e := ta.a.panels[0].Current(); e == nil || e.Name != "needle.cfg" {
		t.Errorf("the cursor is on %+v, want the hit", e)
	}
}

func TestSearchByContentAndNothingFound(t *testing.T) {
	ta := startTestApp(t, config.Default())
	if err := os.WriteFile(filepath.Join(ta.dir, "doc.txt"), []byte("the Secret word"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlF)
	ta.key(tcell.KeyTab) // to the content field
	ta.typeText("zzz-not-there")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the 'nothing found' note", func() bool {
		_, _, ok := findAbove(ta, "Nothing found.")
		return ok
	})
	ta.key(tcell.KeyEscape)
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v", ta.modalNames())
	}
}
