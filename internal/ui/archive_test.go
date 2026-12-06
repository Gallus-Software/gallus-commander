package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func (ta *testApp) altKey(r rune) {
	ta.screen.InjectKey(tcell.KeyRune, r, tcell.ModAlt)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
}

func (ta *testApp) exists(name string) bool {
	_, err := os.Stat(filepath.Join(ta.dir, name))
	return err == nil
}

func TestAltKPacksAndAltXUnpacks(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown) // a.txt
	ta.altKey('k')
	if !ta.hasModal("pack") {
		t.Fatalf("modals = %v, want the pack dialog", ta.modalNames())
	}
	ta.key(tcell.KeyTab) // format
	ta.key(tcell.KeyTab) // OK
	ta.key(tcell.KeyEnter)
	ta.waitFor("a.tar.gz", func() bool { return ta.exists("a.tar.gz") })
	ta.waitFor("the job to end", func() bool { return len(ta.modalNames()) == 0 })

	// Unpack it into a new directory: a.tar.gz is sorted before a.txt.
	ta.key(tcell.KeyUp)
	ta.altKey('x')
	if !ta.hasModal("unpack") {
		t.Fatalf("modals = %v, want the unpack dialog", ta.modalNames())
	}
	ta.typeText(string(filepath.Separator) + "out")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the extracted file", func() bool { return ta.exists(filepath.Join("out", "a.txt")) })
	if got := ta.fileContent(filepath.Join("out", "a.txt")); got != "a" {
		t.Errorf("a.txt in out = %q", got)
	}
}

func TestUnpackOfANonArchiveIsRefused(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown) // a.txt
	ta.altKey('x')
	if !ta.hasModal("info") || ta.hasModal("unpack") {
		t.Errorf("modals = %v, want only the information", ta.modalNames())
	}
}

func TestPackAndUnpackAreInTheFileMenu(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF9)
	for _, want := range []string{"Pack …", "Unpack …", "Alt+K", "Alt+X"} {
		if _, _, ok := findAbove(ta, want); !ok {
			t.Errorf("%q missing in the File menu:\n%s", want, dumpScreen(ta.screen))
		}
	}
}

func TestAltROpensThePermissionsDialogAndChangesTheMode(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyDown) // a.txt
	ta.altKey('r')
	if !ta.hasModal("attrs") {
		// Local owner names are read in the background.
		ta.waitFor("the dialog", func() bool { return ta.hasModal("attrs") })
	}
	if _, _, ok := findAbove(ta, "Permissions (octal):"); !ok {
		t.Errorf("the mode field is missing:\n%s", dumpScreen(ta.screen))
	}
	ta.key(tcell.KeyEscape)
	if ta.hasModal("attrs") {
		t.Error("Esc must close the dialog")
	}
}

func TestPermissionsDialogChangesTheModeOfTheFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX permissions; run on Linux")
	}
	ta := startTestApp(t, config.Default())
	target := filepath.Join(ta.dir, "a.txt")
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	ta.key(tcell.KeyDown) // a.txt
	ta.altKey('r')
	ta.waitFor("the dialog", func() bool { return ta.hasModal("attrs") })
	for i := 0; i < 5; i++ {
		ta.key(tcell.KeyBackspace2)
	}
	ta.typeText("600")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the new mode", func() bool {
		info, err := os.Stat(target)
		return err == nil && info.Mode().Perm() == 0o600
	})
}
