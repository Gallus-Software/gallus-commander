package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/archive"
	"guisan/internal/config"
	"guisan/internal/vfs"
)

// archiveApp starts the application with panel 0 in a directory holding the
// archive "pack.tar.gz" (with a.txt and sub/b.txt) and panel 1 in another
// directory with n.txt. Panel 0 is active and its cursor is on the archive.
func archiveApp(t *testing.T) (ta *testApp, other string, archivePath string) {
	t.Helper()
	other = t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "n.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	for name, content := range map[string]string{"a.txt": "alpha", "sub/b.txt": "beta"} {
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ta = startTestAppOpts(t, config.Default(), func(o *Options) { o.StartDirs[1] = other })
	archivePath = filepath.Join(ta.dir, "pack.tar.gz")
	local := vfs.NewLocal()
	if _, err := archive.Pack(context.Background(), local, src, []string{"a.txt", "sub"}, local, archivePath, archive.TarGz, vfs.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := ta.a.panels[0].Reload(); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	return ta, other, archivePath
}

// enterArchive moves the cursor to pack.tar.gz and opens it.
func enterArchive(t *testing.T, ta *testApp) {
	t.Helper()
	moveTo(t, ta, "pack.tar.gz")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the archive to open", func() bool {
		_, path, names := ta.panelState(0)
		return path == "/" && len(names) == 2
	})
}

// moveTo puts the cursor of the active panel on the named entry.
func moveTo(t *testing.T, ta *testApp, name string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		var cur string
		done := make(chan struct{})
		ta.a.app.QueueUpdate(func() {
			if e := ta.a.panels[ta.a.active].Current(); e != nil {
				cur = e.Name
			}
			close(done)
		})
		<-done
		if cur == name {
			return
		}
		ta.key(tcell.KeyDown)
	}
	t.Fatalf("cursor never reached %q:\n%s", name, dumpScreen(ta.screen))
}

func mountedNames(t *testing.T, archivePath, dir string) string {
	t.Helper()
	a, err := archive.Mount(context.Background(), vfs.NewLocal(), archivePath, vfs.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	list, err := a.List(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range list {
		out = append(out, e.Name)
	}
	return strings.Join(sortedStrings(out), " ")
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func TestEnterOpensAnArchiveAndBackspaceLeavesIt(t *testing.T) {
	ta, _, _ := archiveApp(t)
	enterArchive(t, ta)
	if _, _, ok := findAbove(ta, "pack.tar.gz:/"); !ok {
		t.Errorf("the panel title does not name the archive:\n%s", dumpScreen(ta.screen))
	}
	ta.key(tcell.KeyBackspace2) // ".." at the top leaves the archive
	ta.waitFor("the directory again", func() bool {
		_, path, _ := ta.panelState(0)
		return path == ta.dir
	})
	if e := ta.a.panels[0].Current(); e == nil || e.Name != "pack.tar.gz" {
		t.Errorf("the cursor is on %+v, want the archive we left", e)
	}
}

func TestF5CopiesAFileOutOfAnArchive(t *testing.T) {
	ta, other, _ := archiveApp(t)
	enterArchive(t, ta)
	moveTo(t, ta, "a.txt")
	ta.key(tcell.KeyF5)
	ta.key(tcell.KeyEnter) // the target is the other panel's directory
	ta.waitFor("the copy", func() bool {
		b, err := os.ReadFile(filepath.Join(other, "a.txt"))
		return err == nil && string(b) == "alpha"
	})
}

func TestF5CopiesAFileIntoAnArchive(t *testing.T) {
	ta, _, archivePath := archiveApp(t)
	enterArchive(t, ta)
	ta.key(tcell.KeyTab) // the other panel, n.txt is the only file
	ta.key(tcell.KeyDown)
	ta.key(tcell.KeyF5)
	ta.key(tcell.KeyEnter) // the target is the archive's directory "/"
	ta.waitFor("n.txt in the archive file", func() bool {
		return strings.Contains(mountedNames(t, archivePath, "/"), "n.txt")
	})
	ta.waitFor("the job to end", func() bool { return len(ta.modalNames()) == 0 })
	if got := mountedNames(t, archivePath, "/"); got != "a.txt n.txt sub" {
		t.Errorf("archive root = %q", got)
	}
	if _, _, names := ta.panelState(0); len(names) != 3 {
		t.Errorf("the panel shows %v, want three entries", names)
	}
}

func TestF8DeletesAFileInsideAnArchive(t *testing.T) {
	ta, _, archivePath := archiveApp(t)
	enterArchive(t, ta)
	moveTo(t, ta, "a.txt")
	ta.key(tcell.KeyF8)
	ta.clickAbove(" Yes ")
	ta.waitFor("the file to be gone from the archive", func() bool {
		return mountedNames(t, archivePath, "/") == "sub"
	})
	ta.waitFor("the job to end", func() bool { return len(ta.modalNames()) == 0 })
	if got := mountedNames(t, archivePath, "/sub"); got != "b.txt" {
		t.Errorf("sub = %q, the other entries must stay", got)
	}
}

func TestEnterOnAPlainFileDoesNothing(t *testing.T) {
	ta, _, _ := archiveApp(t)
	moveTo(t, ta, "a.txt")
	ta.key(tcell.KeyEnter)
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v", ta.modalNames())
	}
	if _, path, _ := ta.panelState(0); path != ta.dir {
		t.Errorf("path = %q", path)
	}
}

func TestLargeTarArchiveAsksBeforeOpening(t *testing.T) {
	old := archiveWarnUnit
	archiveWarnUnit = 1 // the limit of 100 "megabytes" is 100 bytes: every tar archive is large
	t.Cleanup(func() { archiveWarnUnit = old })

	ta, _, _ := archiveApp(t)
	moveTo(t, ta, "pack.tar.gz")
	ta.key(tcell.KeyEnter)
	if !ta.hasModal("archivelarge") {
		t.Fatalf("modals = %v, want the warning", ta.modalNames())
	}
	// A stray Enter answers No: nothing is opened.
	ta.key(tcell.KeyEnter)
	if len(ta.modalNames()) != 0 {
		t.Fatalf("modals = %v after No", ta.modalNames())
	}
	if _, path, _ := ta.panelState(0); path != ta.dir {
		t.Fatalf("path = %q, the archive must not be opened after No", path)
	}

	ta.key(tcell.KeyEnter)
	ta.clickAbove(" Yes ")
	ta.waitFor("the archive to open", func() bool {
		_, path, names := ta.panelState(0)
		return path == "/" && len(names) == 2
	})
}

func TestSmallArchiveOpensWithoutAWarning(t *testing.T) {
	ta, _, _ := archiveApp(t)
	enterArchive(t, ta) // the default limit is far above the test archive
	if ta.hasModal("archivelarge") {
		t.Error("a small archive must not ask")
	}
}

func TestSettingsCanTurnTheArchiveWarningOff(t *testing.T) {
	old := archiveWarnUnit
	archiveWarnUnit = 1
	t.Cleanup(func() { archiveWarnUnit = old })

	s := config.Default()
	s.ArchiveWarnMB = 0 // never ask
	ta, _, _ := archiveApp(t)
	ta.a.app.QueueUpdate(func() { ta.a.settings = s })
	ta.sync()
	moveTo(t, ta, "pack.tar.gz")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the archive to open", func() bool {
		_, path, names := ta.panelState(0)
		return path == "/" && len(names) == 2
	})
	if ta.hasModal("archivelarge") {
		t.Error("with the limit at 0 the archive must open without a question")
	}
}

func TestSettingsDialogShowsTheArchiveLimit(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.key(tcell.KeyF12)
	if _, _, ok := findAbove(ta, "Warn about archives from (MB, 0 = never)"); !ok {
		t.Errorf("the archive setting is missing:\n%s", dumpScreen(ta.screen))
	}
	if _, _, ok := findAbove(ta, "Save"); !ok {
		t.Errorf("the buttons are cut off:\n%s", dumpScreen(ta.screen))
	}
}

func TestReadOnlyArchiveOpensAndRefusesChanges(t *testing.T) {
	ta, other, _ := archiveApp(t)
	// The 7z fixture of the archive package holds a.txt and sub/b.txt.
	data, err := os.ReadFile(filepath.Join("..", "archive", "testdata", "sample.7z"))
	if err != nil {
		t.Skipf("fixture not found: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ta.dir, "ro.7z"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ta.a.panels[0].Reload(); err != nil {
		t.Fatal(err)
	}
	ta.sync()
	moveTo(t, ta, "ro.7z")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the archive to open", func() bool {
		_, path, names := ta.panelState(0)
		return path == "/" && len(names) == 2
	})
	moveTo(t, ta, "a.txt")
	ta.key(tcell.KeyF5)
	ta.key(tcell.KeyEnter)
	ta.waitFor("the copy", func() bool {
		b, err := os.ReadFile(filepath.Join(other, "a.txt"))
		return err == nil && string(b) == "alpha"
	})
	ta.waitFor("the job to end", func() bool { return len(ta.modalNames()) == 0 })
	// Deleting inside a read-only archive is refused with a message.
	ta.key(tcell.KeyF8)
	ta.clickAbove(" Yes ")
	ta.waitFor("the error", func() bool { return ta.hasModal("error") || ta.hasModal("opresult") || len(ta.modalNames()) > 0 })
	if _, _, names := ta.panelState(0); len(names) != 2 {
		t.Errorf("the panel shows %v, the file must still be there", names)
	}
	// Leave the archive and wait until it is released; Windows cannot delete
	// a file that is still open when the test directory is removed.
	for i := 0; i < 5 && len(ta.modalNames()) > 0; i++ {
		ta.key(tcell.KeyEscape)
	}
	ta.key(tcell.KeyBackspace2)
	ta.waitFor("the archive to be released", func() bool {
		_, path, _ := ta.panelState(0)
		if path != ta.dir {
			return false
		}
		moved := filepath.Join(ta.dir, "ro-moved.7z")
		if os.Rename(filepath.Join(ta.dir, "ro.7z"), moved) != nil {
			return false
		}
		return true
	})
}
