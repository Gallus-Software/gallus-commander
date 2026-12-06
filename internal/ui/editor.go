package ui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"guisan/internal/vfs"
)

// ErrNoEditor is returned when the configured external editor is not installed.
var ErrNoEditor = errors.New("no editor found")

// externalAuto is the setting value that selects the editor automatically.
const externalAuto = "auto"

// editorCommand resolves the external editor setting. "auto" means $EDITOR,
// then joe, nano and vi; any other value is a command with optional
// arguments. The result is the command without the file name.
func editorCommand(setting string, getenv func(string) string, lookPath func(string) (string, error)) ([]string, error) {
	setting = strings.TrimSpace(setting)
	var candidates [][]string
	if setting == externalAuto {
		if fields := strings.Fields(getenv("EDITOR")); len(fields) > 0 {
			candidates = append(candidates, fields)
		}
		for _, name := range []string{"joe", "nano", "vi"} {
			candidates = append(candidates, []string{name})
		}
	} else if fields := strings.Fields(setting); len(fields) > 0 {
		candidates = append(candidates, fields)
	}
	for _, c := range candidates {
		if _, err := lookPath(c[0]); err == nil {
			return c, nil
		}
	}
	if setting == externalAuto || setting == "" {
		return nil, ErrNoEditor
	}
	return nil, fmt.Errorf("%w: %s", ErrNoEditor, strings.Fields(setting)[0])
}

// editCurrent is F4: the external editor when one is set, else the internal one.
func (a *App) editCurrent() {
	panel := a.panels[a.active]
	e := panel.Current()
	if e == nil || e.IsDir {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("edit.notfile"))
		return
	}
	a.editFile(panel.FS(), panel.FS().Join(panel.Path(), e.Name), *e)
}

// editFile edits a file with the external editor when one is set, else with
// the internal one.
func (a *App) editFile(fsys vfs.FS, path string, e vfs.Entry) {
	if strings.TrimSpace(a.settings.Editor) == "" {
		a.editFileInternal(fsys, path, e)
		return
	}
	a.editExternalFile(fsys, path, e)
}

// editExternal opens the file under the cursor in the external editor. A file
// on another file system (remote, archive) is copied to a temporary directory
// first and written back when the editor changed it.
func (a *App) editExternal() {
	panel := a.panels[a.active]
	e := panel.Current()
	if e == nil || e.IsDir {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("edit.notfile"))
		return
	}
	a.editExternalFile(panel.FS(), panel.FS().Join(panel.Path(), e.Name), *e)
}

func (a *App) editExternalFile(fsys vfs.FS, path string, e vfs.Entry) {
	argv, err := editorCommand(a.settings.Editor, getenv, exec.LookPath)
	if err != nil {
		text := a.tr.T("edit.noeditor.auto")
		if setting := strings.TrimSpace(a.settings.Editor); setting != externalAuto {
			text = a.tr.T("edit.noeditor", strings.Fields(setting)[0])
		}
		a.showMessage("error", a.tr.T("error.title"), text)
		return
	}
	if fsys.ID() != "local" {
		a.editRemoteExternal(fsys, path, e, argv)
		return
	}
	runErr := runInTerminal(a, filepath.Dir(path), append(argv, path), false)
	for _, p := range a.panels {
		if err := p.Reload(); err != nil {
			a.showError(err)
		}
	}
	if runErr != nil {
		a.showOpError(runErr)
	}
}

// editRemoteExternal downloads the file, runs the editor on the copy and
// uploads the copy again when its content changed.
func (a *App) editRemoteExternal(fsys vfs.FS, path string, entry vfs.Entry, argv []string) {
	if entry.Size > remoteEditMax {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("edit.toolarge", humanSize(remoteEditMax)))
		return
	}
	go func() {
		dir, local, before, err := downloadForEdit(fsys, path, entry.Name)
		a.app.QueueUpdateDraw(func() {
			if err != nil {
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				a.showOpError(err)
				return
			}
			runErr := runInTerminal(a, dir, append(argv, local), false)
			after, rerr := os.ReadFile(local)
			if rerr != nil {
				_ = os.RemoveAll(dir)
				a.showOpError(fmt.Errorf("read edited copy: %w", rerr))
				return
			}
			_ = os.RemoveAll(dir)
			if runErr != nil {
				a.showOpError(runErr)
				return
			}
			if bytes.Equal(before, after) {
				return
			}
			s := &editSession{app: a, fsys: fsys, path: path, name: entry.Name, loaded: entry}
			s.save2(after)
		})
	}()
}

// remoteEditMax is the largest remote file that is copied for the external editor.
const remoteEditMax = 64 << 20

// downloadForEdit copies a file into a new temporary directory. It returns the
// directory, the local path and the original content.
func downloadForEdit(fsys vfs.FS, path, name string) (dir, local string, data []byte, err error) {
	in, err := fsys.Open(path)
	if err != nil {
		return "", "", nil, err
	}
	defer in.Close()
	data, err = io.ReadAll(io.LimitReader(in, remoteEditMax+1))
	if err != nil {
		return "", "", nil, fmt.Errorf("read %q: %w", path, err)
	}
	if len(data) > remoteEditMax {
		return "", "", nil, fmt.Errorf("read %q: file grew beyond the limit", path)
	}
	dir, err = os.MkdirTemp("", "gcom-edit-")
	if err != nil {
		return "", "", nil, fmt.Errorf("create temporary directory: %w", err)
	}
	local = filepath.Join(dir, filepath.Base(name))
	if err := os.WriteFile(local, data, 0o600); err != nil {
		return dir, "", nil, fmt.Errorf("write temporary copy: %w", err)
	}
	return dir, local, data, nil
}
