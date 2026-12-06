package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/hotlist"
)

func TestCtrlDAddsTheCurrentDirectoryToTheHotlist(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyCtrlD)
	if !ta.hasModal("hotlist") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	ta.key(tcell.KeyInsert)
	if !ta.hasModal("hotlistname") {
		t.Fatalf("modals = %v, want the name question", ta.modalNames())
	}
	ta.typeText("Work")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the entry", func() bool { return len(ta.a.hotlist.List()) == 1 })
	e := ta.a.hotlist.List()[0]
	if e.Path != ta.dir || e.Connection != "" || e.Name == "" {
		t.Errorf("entry = %+v, want path %q on this computer", e, ta.dir)
	}
	if !ta.hasModal("hotlist") {
		t.Errorf("the list must come back, modals = %v", ta.modalNames())
	}
}

func TestHotlistEnterOpensTheDirectory(t *testing.T) {
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "here.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := startTestApp(t, config.Default())
	if _, err := ta.a.hotlist.Add(hotlist.Entry{Name: "T", Path: target}); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlD)
	ta.key(tcell.KeyEnter)
	ta.waitFor("the directory", func() bool {
		_, path, names := ta.panelState(0)
		return path == target && len(names) > 0
	})
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v", ta.modalNames())
	}
}

func TestHotlistDeleteAsksFirst(t *testing.T) {
	ta := startTestApp(t, config.Default())
	if _, err := ta.a.hotlist.Add(hotlist.Entry{Name: "T", Path: ta.dir}); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyCtrlD)
	ta.key(tcell.KeyDelete)
	if !ta.hasModal("hotlistdelete") {
		t.Fatalf("modals = %v", ta.modalNames())
	}
	ta.key(tcell.KeyEnter) // the default answer is No
	if len(ta.a.hotlist.List()) != 1 {
		t.Fatal("No must keep the entry")
	}
	ta.key(tcell.KeyDelete)
	ta.clickAbove(" Yes ")
	ta.waitFor("the entry to go", func() bool { return len(ta.a.hotlist.List()) == 0 })
}

func TestHotlistIsInThePanelMenu(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.altKey('p')
	if _, _, ok := findAbove(ta, "Ctrl+D"); !ta.hasModal(menuModal) || !ok {
		t.Errorf("the Panel menu has no hotlist entry:\n%s", dumpScreen(ta.screen))
	}
}
