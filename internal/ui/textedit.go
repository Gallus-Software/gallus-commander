package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/vfs"
)

// editMaxSize is the largest file the internal editor opens.
const editMaxSize = 8 << 20

// Reasons why a file cannot be opened in the internal editor.
var (
	errEditBinary  = errors.New("file contains binary data")
	errEditNotUTF8 = errors.New("file is not UTF-8")
)

// prepareEditText validates file content for editing and normalises line
// endings: CRLF becomes LF, and crlf records that it must be restored.
func prepareEditText(data []byte) (text string, crlf bool, err error) {
	if bytes.IndexByte(data, 0) >= 0 {
		return "", false, errEditBinary
	}
	if !utf8.Valid(data) {
		return "", false, errEditNotUTF8
	}
	text = string(data)
	if strings.Contains(text, "\r\n") {
		crlf = true
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	return text, crlf, nil
}

// encodeEditText turns editor text back into file content.
func encodeEditText(text string, crlf bool) []byte {
	if crlf {
		text = strings.ReplaceAll(text, "\n", "\r\n")
	}
	return []byte(text)
}

// searchText finds term in text, starting at byte offset from and wrapping
// around to the beginning. The search ignores case. It returns the byte range
// of the match.
func searchText(text, term string, from int) (start, end int, ok bool) {
	if term == "" {
		return 0, 0, false
	}
	haystack, needle := text, term
	// Lower-casing can change byte lengths for some characters; only use it
	// when offsets stay valid.
	if lower := strings.ToLower(text); len(lower) == len(text) {
		haystack, needle = lower, strings.ToLower(term)
	}
	if from < 0 || from > len(haystack) {
		from = 0
	}
	if i := strings.Index(haystack[from:], needle); i >= 0 {
		return from + i, from + i + len(needle), true
	}
	if i := strings.Index(haystack[:min(len(haystack), from+len(needle)-1)], needle); i >= 0 {
		return i, i + len(needle), true
	}
	return 0, 0, false
}

// writeFile saves data under path. Regular files are written to a temporary
// file first and then renamed over the original, so that a failure never
// leaves a half-written file. Symbolic links are written in place.
func writeFile(fsys vfs.FS, path string, perm fs.FileMode, data []byte, inPlace bool) error {
	target := path
	if !inPlace {
		target = path + ".gcom-tmp"
	}
	w, err := fsys.Create(target, perm|0o600)
	if err != nil {
		return err
	}
	_, werr := w.Write(data)
	cerr := w.Close()
	if werr == nil && cerr != nil {
		werr = fmt.Errorf("close %q: %w", target, cerr)
	} else if werr != nil {
		werr = fmt.Errorf("write %q: %w", target, werr)
	}
	if werr != nil {
		if !inPlace {
			_ = fsys.Remove(target)
		}
		return werr
	}
	if inPlace {
		return nil
	}
	if err := fsys.Rename(target, path); err != nil {
		_ = fsys.Remove(target)
		return err
	}
	return nil
}

// editSession is one open file in the internal editor.
type editSession struct {
	app  *App
	fsys vfs.FS
	path string
	name string

	area     *tview.TextArea
	crlf     bool
	modified bool
	loaded   vfs.Entry // state of the file when it was loaded or last saved
	find     string    // last search term
}

// editInternal opens the file under the cursor in the internal editor.
func (a *App) editInternal() {
	panel := a.panels[a.active]
	e := panel.Current()
	if e == nil || e.IsDir {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("edit.notfile"))
		return
	}
	a.editFileInternal(panel.FS(), panel.FS().Join(panel.Path(), e.Name), *e)
}

// editFileInternal opens a file in the internal editor.
func (a *App) editFileInternal(fsys vfs.FS, path string, e vfs.Entry) {
	if e.Size > editMaxSize {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("edit.toolarge", humanSize(editMaxSize)))
		return
	}
	s := &editSession{app: a, fsys: fsys, path: path, name: e.Name}
	go func() {
		data, entry, err := s.read()
		a.app.QueueUpdateDraw(func() {
			if err != nil {
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("view.error", err.Error()))
				return
			}
			text, crlf, perr := prepareEditText(data)
			switch {
			case errors.Is(perr, errEditBinary):
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("edit.binary"))
			case errors.Is(perr, errEditNotUTF8):
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("edit.notutf8"))
			default:
				s.crlf, s.loaded = crlf, entry
				s.show(text)
			}
		})
	}()
}

func (s *editSession) read() ([]byte, vfs.Entry, error) {
	entry, err := s.fsys.Stat(s.path)
	if err != nil {
		return nil, vfs.Entry{}, err
	}
	in, err := s.fsys.Open(s.path)
	if err != nil {
		return nil, vfs.Entry{}, err
	}
	defer in.Close()
	data, err := io.ReadAll(io.LimitReader(in, editMaxSize+1))
	if err != nil {
		return nil, vfs.Entry{}, fmt.Errorf("read %q: %w", s.path, err)
	}
	if len(data) > editMaxSize {
		return nil, vfs.Entry{}, fmt.Errorf("read %q: file grew beyond the editor limit", s.path)
	}
	return data, entry, nil
}

func (s *editSession) show(text string) {
	a := s.app
	s.area = tview.NewTextArea().SetWrap(false)
	s.area.SetText(text, false)
	s.area.SetBorder(true)
	s.area.SetChangedFunc(func() {
		s.modified = true
		s.updateTitle()
	})
	s.area.SetMovedFunc(s.updateTitle)
	s.updateTitle()

	enabled := func() bool {
		n := len(a.modals)
		return n > 0 && a.modals[n-1].name == "editor"
	}
	bar := tview.NewFlex()
	for _, k := range []struct {
		num, label string
		action     func()
	}{
		{"2", a.tr.T("edit.key.save"), func() { s.save(nil) }},
		{"7", a.tr.T("edit.key.find"), s.askFind},
		{"10", a.tr.T("edit.key.close"), s.close},
	} {
		cell, width := a.barCell(k.num, k.label, enabled, k.action)
		bar.AddItem(cell, 0, width, false)
	}
	bar.AddItem(tview.NewBox().SetBackgroundColor(a.theme.BarBG), 0, 12, false)

	s.area.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyF2, tcell.KeyCtrlS:
			s.save(nil)
			return nil
		case tcell.KeyF7:
			s.askFind()
			return nil
		case tcell.KeyF10, tcell.KeyEscape:
			s.close()
			return nil
		}
		return ev
	})

	layout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(s.area, 0, 1, true).
		AddItem(bar, 1, 0, false)
	a.showModal("editor", layout, s.area)
	a.modals[len(a.modals)-1].bounds = layout
	s.modified = false
	s.updateTitle()
}

func (s *editSession) updateTitle() {
	row, col, _, _ := s.area.GetCursor()
	title := s.app.tr.T("edit.title", s.name)
	if s.modified {
		title += " * "
	}
	title += " " + s.app.tr.T("edit.pos", row+1, col+1)
	s.area.SetTitle(" " + title + " ")
}

// close leaves the editor, asking first when there are unsaved changes.
func (s *editSession) close() {
	a := s.app
	if !s.modified {
		a.closeModal("editor")
		return
	}
	modal := tview.NewModal().
		SetText(a.tr.T("edit.unsaved", s.name)).
		AddButtons([]string{a.tr.T("button.save"), a.tr.T("button.discard"), a.tr.T("button.cancel")})
	modal.SetDoneFunc(func(index int, _ string) {
		a.closeModal("editunsaved")
		switch index {
		case 0:
			s.save(func() { a.closeModal("editor") })
		case 1:
			a.closeModal("editor")
		}
	})
	a.showModal("editunsaved", modal, modal)
}

// save writes the file in the background. after runs on success.
func (s *editSession) save(after func()) {
	a := s.app
	data := encodeEditText(s.area.GetText(), s.crlf)
	go func() {
		current, err := s.fsys.Stat(s.path)
		changed := err == nil && (!current.ModTime.Equal(s.loaded.ModTime) || current.Size != s.loaded.Size)
		a.app.QueueUpdateDraw(func() {
			switch {
			case err != nil && !errors.Is(err, fs.ErrNotExist):
				a.showOpError(err)
			case changed:
				s.confirmOverwrite(data, after)
			default:
				s.write(data, after)
			}
		})
	}()
}

// save2 writes data that did not come from the text area (an external editor's
// result), asking first when the file changed in the meantime.
func (s *editSession) save2(data []byte) {
	a := s.app
	go func() {
		current, err := s.fsys.Stat(s.path)
		changed := err == nil && (!current.ModTime.Equal(s.loaded.ModTime) || current.Size != s.loaded.Size)
		a.app.QueueUpdateDraw(func() {
			switch {
			case err != nil && !errors.Is(err, fs.ErrNotExist):
				a.showOpError(err)
			case changed:
				s.confirmOverwrite(data, nil)
			default:
				s.write(data, nil)
			}
		})
	}()
}

func (s *editSession) confirmOverwrite(data []byte, after func()) {
	a := s.app
	modal := tview.NewModal().
		SetText(a.tr.T("edit.changed", s.name)).
		AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
	modal.SetFocus(1)
	modal.SetDoneFunc(func(index int, _ string) {
		a.closeModal("editchanged")
		if index == 0 {
			s.write(data, after)
		}
	})
	a.showModal("editchanged", modal, modal)
}

func (s *editSession) write(data []byte, after func()) {
	a := s.app
	perm := s.loaded.Mode.Perm()
	// Archives cannot rename, so they are written in place.
	inPlace := s.loaded.IsSymlink || isArchiveFS(s.fsys)
	go func() {
		err := writeFile(s.fsys, s.path, perm, data, inPlace)
		if err == nil {
			err = flushFS(context.Background(), s.fsys, vfs.Options{})
		}
		var entry vfs.Entry
		if err == nil {
			entry, err = s.fsys.Stat(s.path)
		}
		a.app.QueueUpdateDraw(func() {
			if err != nil {
				a.showOpError(err)
				return
			}
			s.loaded = entry
			s.modified = false
			if s.area != nil {
				s.updateTitle()
			}
			for _, p := range a.panels {
				if rerr := p.Reload(); rerr != nil {
					a.showError(rerr)
				}
			}
			if after != nil {
				after()
			}
		})
	}()
}

func (s *editSession) askFind() {
	a := s.app
	a.prompt("editfind", a.tr.T("edit.find.title"), a.tr.T("edit.find.prompt"), s.find, func(term string) {
		if term == "" {
			return
		}
		s.find = term
		s.findNext()
	})
}

// findNext selects the next match after the cursor and scrolls to it.
func (s *editSession) findNext() {
	a := s.app
	text := s.area.GetText()
	_, _, end := s.area.GetSelection()
	start, stop, ok := searchText(text, s.find, end)
	if !ok {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("edit.find.notfound", s.find))
		return
	}
	s.area.Select(start, stop)
	line := strings.Count(text[:start], "\n")
	_, _, _, height := s.area.GetInnerRect()
	if offset, _ := s.area.GetOffset(); line < offset || line >= offset+height {
		s.area.SetOffset(max(0, line-height/2), 0)
	}
	s.updateTitle()
}
