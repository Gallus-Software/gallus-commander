package ui

import (
	"context"
	"io"

	"guisan/internal/archive"
	"guisan/internal/vfs"
	"os"
	"os/exec"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// A file inside an archive is copied out, edited by the external editor and
// written back.
func TestExternalEditorWorksInsideAnArchive(t *testing.T) {
	ta, _, archivePath := archiveApp(t)
	enterArchive(t, ta)
	// Any program that exists will do; the run is replaced below.
	for _, name := range []string{"sh", "cmd", "go"} {
		if _, err := exec.LookPath(name); err == nil {
			ta.a.settings.Editor = name
			break
		}
	}
	var edited string
	old := runInTerminal
	runInTerminal = func(_ *App, _ string, argv []string, _ bool) error {
		edited = argv[len(argv)-1]
		return os.WriteFile(edited, []byte("changed by editor"), 0o600)
	}
	t.Cleanup(func() { runInTerminal = old })

	moveTo(t, ta, "a.txt")
	ta.key(tcell.KeyF4)
	ta.waitFor("the editor to run", func() bool { return edited != "" })
	ta.waitFor("the archive to hold the new text", func() bool {
		return mountedFile(t, archivePath, "/a.txt") == "changed by editor"
	})
	if _, err := os.Stat(edited); err == nil {
		t.Error("the temporary copy must be removed")
	}
}

// mountedFile reads a file from an archive, or "" when it cannot be read.
func mountedFile(t *testing.T, archivePath, name string) string {
	t.Helper()
	a, err := archive.Mount(context.Background(), vfs.NewLocal(), archivePath, vfs.Options{})
	if err != nil {
		return ""
	}
	defer a.Close()
	in, err := a.Open(name)
	if err != nil {
		return ""
	}
	defer in.Close()
	data, _ := io.ReadAll(in)
	return string(data)
}
