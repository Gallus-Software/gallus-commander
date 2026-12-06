package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/connections"
	"guisan/internal/i18n"
	"guisan/internal/vfs"
)

// testApp runs the application on a simulated 100x30 screen.
type testApp struct {
	t      *testing.T
	a      *App
	screen tcell.SimulationScreen
	dir    string
}

func startTestApp(t *testing.T, settings config.Settings) *testApp {
	t.Helper()
	return startTestAppOpts(t, settings, nil)
}

// startTestAppOpts is startTestApp with a chance to adjust the start options.
func startTestAppOpts(t *testing.T, settings config.Settings, adjust func(*Options)) *testApp {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr, err := i18n.New(i18n.LangEN)
	if err != nil {
		t.Fatal(err)
	}
	conns, err := connections.Load(filepath.Join(t.TempDir(), "connections.toml"))
	if err != nil {
		t.Fatal(err)
	}
	opts := Options{addrs: func() []lanAddr { return nil }, StartDirs: [2]string{dir, dir}, Settings: settings, Connections: conns, Secrets: newMemSecrets()}
	if adjust != nil {
		adjust(&opts)
	}
	a := newApp(tr, vfs.NewLocal(), opts)

	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(100, 30)
	a.app.SetScreen(screen)

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = a.app.Run()
	}()
	ta := &testApp{t: t, a: a, screen: screen, dir: dir}
	t.Cleanup(func() {
		a.app.Stop()
		<-done
	})
	ta.sync()
	return ta
}

// sync waits until the event loop has processed everything queued so far.
func (ta *testApp) sync() {
	ta.t.Helper()
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() { close(done) })
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		ta.t.Fatal("event loop did not respond")
	}
}

func (ta *testApp) modalNames() []string {
	ta.sync()
	var names []string
	ta.a.app.QueueUpdate(func() {})
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() {
		for _, m := range ta.a.modals {
			names = append(names, m.name)
		}
		close(done)
	})
	<-done
	return names
}

func (ta *testApp) key(k tcell.Key) {
	ta.screen.InjectKey(k, 0, tcell.ModNone)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
}

func (ta *testApp) click(x, y int) {
	ta.screen.InjectMouse(x, y, tcell.Button1, tcell.ModNone)
	time.Sleep(30 * time.Millisecond)
	ta.screen.InjectMouse(x, y, tcell.ButtonNone, tcell.ModNone)
	time.Sleep(80 * time.Millisecond)
	ta.sync()
}

func TestF12OpensSettings(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF12)
	if names := ta.modalNames(); len(names) != 1 || names[0] != "settings" {
		t.Errorf("modals = %v, want [settings]", names)
	}
}

func TestDeleteKeyAsksForConfirmation(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown) // from ".." to a.txt
	ta.key(tcell.KeyDelete)
	if names := ta.modalNames(); len(names) != 1 || names[0] != "delete" {
		t.Errorf("modals = %v, want [delete]", names)
	}
	if _, err := os.Stat(filepath.Join(ta.dir, "a.txt")); err != nil {
		t.Errorf("nothing may be deleted before confirming: %v", err)
	}
}

func TestClickOnFunctionKeyBar(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.clickText("Quit")
	if names := ta.modalNames(); len(names) != 1 || names[0] != "quit" {
		t.Errorf("modals = %v, want [quit]", names)
	}
}

func TestClickOnFunctionKeyBarKeepsPanelFocus(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.clickText("Help") // F1
	if names := ta.modalNames(); len(names) != 1 || names[0] != "help" {
		t.Fatalf("modals = %v, want [help]", names)
	}
	ta.key(tcell.KeyEscape)
	if names := ta.modalNames(); len(names) != 0 {
		t.Errorf("help should be closed, modals = %v", names)
	}
}

func TestClickOnDialogButton(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF10)
	if names := ta.modalNames(); len(names) != 1 {
		t.Fatalf("modals = %v, want the quit dialog", names)
	}
	// Find the "No" button on the screen and click it.
	x, y, ok := findText(ta.screen, "No")
	if !ok {
		t.Fatal("button \"No\" not found on screen")
	}
	ta.click(x, y)
	if names := ta.modalNames(); len(names) != 0 {
		t.Errorf("dialog should be closed after clicking No, modals = %v", names)
	}
}

func TestClickOutsideDialogDoesNotReachPanels(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF12)
	before := ta.a.panels[0].table
	_ = before
	// A click on the function key bar must not run F10 while a dialog is open.
	ta.clickText("Quit")
	if names := ta.modalNames(); len(names) != 1 || names[0] != "settings" {
		t.Errorf("modals = %v, want only [settings]", names)
	}
}

// findText returns the position of the first occurrence of text on screen.
func findText(screen tcell.SimulationScreen, text string) (int, int, bool) {
	cells, w, h := screen.GetContents()
	runes := []rune(text)
	for y := 0; y < h; y++ {
		for x := 0; x+len(runes) <= w; x++ {
			match := true
			for i, r := range runes {
				c := cells[y*w+x+i]
				if len(c.Runes) == 0 || c.Runes[0] != r {
					match = false
					break
				}
			}
			if match {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

// clickText clicks on the first occurrence of text on the screen.
func (ta *testApp) clickText(text string) {
	ta.t.Helper()
	// Function key labels are on the bottom row; search there so that the
	// same words in directory names (test names!) are not hit by mistake.
	_, h := ta.screen.Size()
	x, y, ok := findTextOnRow(ta.screen, text, h-1)
	if !ok {
		ta.t.Fatalf("%q not found on screen", text)
	}
	ta.click(x+1, y)
}

func TestDoubleClickEntersDirectoryInClickedPanelOnly(t *testing.T) {
	ta := startTestApp(t, config.Default())
	sub := filepath.Join(ta.dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	ta.a.app.QueueUpdateDraw(func() {
		for _, p := range ta.a.panels {
			_ = p.Reload()
		}
	})
	ta.sync()
	time.Sleep(100 * time.Millisecond)

	// The directory is listed in both panels; double-click it in the right one.
	x, y, ok := findTextFrom(ta.screen, "/sub", 40)
	if !ok {
		t.Fatal("/sub not found in the right panel")
	}
	ta.click(x+1, y)
	ta.click(x+1, y)

	var left, right string
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() {
		left, right = ta.a.panels[0].Path(), ta.a.panels[1].Path()
		close(done)
	})
	<-done
	if left != ta.dir {
		t.Errorf("left panel changed to %q", left)
	}
	if right != sub {
		t.Errorf("right panel = %q, want %q", right, sub)
	}
}

// findTextFrom is findText restricted to columns from minX on.
func findTextFrom(screen tcell.SimulationScreen, text string, minX int) (int, int, bool) {
	cells, w, h := screen.GetContents()
	runes := []rune(text)
	for y := 0; y < h; y++ {
		for x := minX; x+len(runes) <= w; x++ {
			match := true
			for i, r := range runes {
				c := cells[y*w+x+i]
				if len(c.Runes) == 0 || c.Runes[0] != r {
					match = false
					break
				}
			}
			if match {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

func (ta *testApp) zoomed() bool {
	var z bool
	done := make(chan struct{})
	ta.a.app.QueueUpdate(func() { z = ta.a.zoomed; close(done) })
	<-done
	return z
}

func TestFunctionKeyBarShowsAllTwelveKeys(t *testing.T) {
	ta := startTestApp(t, config.Default())
	for _, label := range []string{"1Help", "2Connect", "9Menu", "10Quit", "11Zoom", "12Config"} {
		if _, _, ok := findText(ta.screen, label); !ok {
			t.Errorf("%q is not fully visible on the key bar", label)
		}
	}
}

func TestF11TogglesZoom(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF11)
	if !ta.zoomed() {
		t.Error("F11 should zoom the active panel")
	}
	ta.key(tcell.KeyF11)
	if ta.zoomed() {
		t.Error("a second F11 should restore both panels")
	}
}

func TestClickOnZoomAndConfig(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.clickText("Zoom")
	if !ta.zoomed() {
		t.Error("clicking Zoom should zoom the panel")
	}
	ta.clickText("Config")
	if names := ta.modalNames(); len(names) != 1 || names[0] != "settings" {
		t.Errorf("modals = %v, want [settings]", names)
	}
}

// findTextOnRow finds text on one screen row.
func findTextOnRow(screen tcell.SimulationScreen, text string, row int) (int, int, bool) {
	cells, w, _ := screen.GetContents()
	runes := []rune(text)
	for x := 0; x+len(runes) <= w; x++ {
		match := true
		for i, r := range runes {
			c := cells[row*w+x+i]
			if len(c.Runes) == 0 || c.Runes[0] != r {
				match = false
				break
			}
		}
		if match {
			return x, row, true
		}
	}
	return 0, 0, false
}

// waitFor polls until cond is true.
func (ta *testApp) waitFor(what string, cond func() bool) {
	ta.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	ta.t.Fatalf("timed out waiting for %s", what)
}

func (ta *testApp) hasModal(name string) bool {
	for _, n := range ta.modalNames() {
		if n == name {
			return true
		}
	}
	return false
}

func (ta *testApp) typeText(s string) {
	for _, r := range s {
		ta.screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	time.Sleep(50 * time.Millisecond)
	ta.sync()
}

func (ta *testApp) fileContent(name string) string {
	b, err := os.ReadFile(filepath.Join(ta.dir, name))
	if err != nil {
		ta.t.Fatal(err)
	}
	return string(b)
}

func TestF4OpensInternalEditorByDefaultAndSaves(t *testing.T) {
	ta := startTestApp(t, config.Default()) // Editor is empty: internal editor
	ta.key(tcell.KeyDown)                   // a.txt
	ta.key(tcell.KeyF4)
	ta.waitFor("the editor", func() bool { return ta.hasModal("editor") })

	ta.typeText("X")
	ta.key(tcell.KeyF2)
	ta.waitFor("the file to be saved", func() bool { return ta.fileContent("a.txt") == "Xa" })

	ta.key(tcell.KeyF10)
	ta.waitFor("the editor to close", func() bool { return !ta.hasModal("editor") })
}

func TestCtrlEOpensInternalEditorEvenWithExternalEditorSet(t *testing.T) {
	s := config.Default()
	s.Editor = "nosuchedit"
	ta := startTestApp(t, s)
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyCtrlE)
	ta.waitFor("the editor", func() bool { return ta.hasModal("editor") })
}

func TestF4WithMissingExternalEditorShowsAnError(t *testing.T) {
	s := config.Default()
	s.Editor = "nosuchedit"
	ta := startTestApp(t, s)
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyF4)
	if names := ta.modalNames(); len(names) != 1 || names[0] != "error" {
		t.Errorf("modals = %v, want [error]", names)
	}
	if _, _, ok := findText(ta.screen, "nosuchedit"); !ok {
		t.Error("the message should name the missing editor")
	}
}

func TestEditorAsksBeforeDiscardingChanges(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyF4)
	ta.waitFor("the editor", func() bool { return ta.hasModal("editor") })
	ta.typeText("X")
	ta.key(tcell.KeyEscape)
	if !ta.hasModal("editunsaved") {
		t.Fatalf("modals = %v, want the unsaved-changes question", ta.modalNames())
	}
	// Discard: the file stays as it was.
	x, y, ok := findText(ta.screen, "Discard")
	if !ok {
		t.Fatal("Discard button not found")
	}
	ta.click(x+1, y)
	ta.waitFor("the editor to close", func() bool { return !ta.hasModal("editor") })
	if got := ta.fileContent("a.txt"); got != "a" {
		t.Errorf("file = %q, want unchanged", got)
	}
}

func TestEditorSaveAndCloseFromUnsavedQuestion(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyF4)
	ta.waitFor("the editor", func() bool { return ta.hasModal("editor") })
	ta.typeText("Y")
	ta.key(tcell.KeyF10)
	ta.key(tcell.KeyEnter) // "Save" is the first button
	ta.waitFor("the editor to close", func() bool { return !ta.hasModal("editor") })
	if got := ta.fileContent("a.txt"); got != "Ya" {
		t.Errorf("file = %q, want Ya", got)
	}
}

func TestEditorRefusesBinaryFiles(t *testing.T) {
	ta := startTestApp(t, config.Default())
	if err := os.WriteFile(filepath.Join(ta.dir, "b.bin"), []byte{1, 0, 2}, 0o644); err != nil {
		t.Fatal(err)
	}
	ta.a.app.QueueUpdateDraw(func() {
		for _, p := range ta.a.panels {
			_ = p.Reload()
		}
	})
	ta.sync()
	ta.key(tcell.KeyDown) // a.txt
	ta.key(tcell.KeyDown) // b.bin
	ta.key(tcell.KeyF4)
	ta.waitFor("the error", func() bool { return ta.hasModal("error") })
	if ta.hasModal("editor") {
		t.Error("a binary file must not open in the editor")
	}
}

func TestEditorKeyBarIsClickable(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyF4)
	ta.waitFor("the editor", func() bool { return ta.hasModal("editor") })
	ta.typeText("Z")
	ta.clickText("Save")
	ta.waitFor("the file to be saved", func() bool { return ta.fileContent("a.txt") == "Za" })
}

// dumpScreen returns the screen content as text, for failure messages.
func dumpScreen(screen tcell.SimulationScreen) string {
	cells, w, h := screen.GetContents()
	var sb strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := cells[y*w+x]
			if len(c.Runes) == 0 {
				sb.WriteRune(' ')
			} else {
				sb.WriteRune(c.Runes[0])
			}
		}
		sb.WriteRune('\n')
	}
	return sb.String()
}
