package ui

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/rivo/tview"

	"guisan/internal/archive"
	"guisan/internal/vfs"
)

// archiveFrame is where a panel was before it entered an archive.
type archiveFrame struct {
	host vfs.FS
	dir  string
	name string // the archive file, for the cursor when coming back
}

// archiveWarnUnit is the size of one megabyte of the setting archive_warn_mb.
// A tar or tar.gz archive has to be read through once to know its contents,
// and a tar.gz is unpacked to a temporary file for that, which can be several
// times larger than the archive. A variable so that tests can lower it.
var archiveWarnUnit int64 = 1 << 20

// archiveWarnSize is the size from which the settings ask first; 0 means never.
func (a *App) archiveWarnSize() int64 {
	return int64(a.settings.ArchiveWarnMB) * archiveWarnUnit
}

// openArchive shows the archive under the cursor as a directory (Enter on an
// archive file). Reading the index runs in the background. A large tar
// archive is only opened after the user confirms.
func (a *App) openArchive(index int, e vfs.Entry) {
	format, ok := archive.Detect(e.Name)
	if !ok || e.IsDir {
		return
	}
	if limit := a.archiveWarnSize(); format.ReadsThrough() && limit > 0 && e.Size >= limit {
		key := "archive.large.tar"
		if format != archive.Tar {
			key = "archive.large.targz"
		}
		modal := tview.NewModal().
			SetText(a.tr.T(key, e.Name, humanSize(e.Size))).
			AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
		modal.SetFocus(1) // a stray Enter does not start a long read
		modal.SetTitle(" " + a.tr.T("archive.large.title") + " ").SetBorder(true)
		modal.SetDoneFunc(func(i int, _ string) {
			a.closeModal("archivelarge")
			if i == 0 {
				a.mountArchive(index, e)
			}
		})
		a.showModal("archivelarge", modal, modal)
		return
	}
	a.mountArchive(index, e)
}

// mountArchive reads the index of the archive in the background and shows it.
func (a *App) mountArchive(index int, e vfs.Entry) {
	panel := a.panels[index]
	host, dir := panel.FS(), panel.Path()
	archivePath := host.Join(dir, e.Name)

	ctx, cancel := context.WithCancel(context.Background())
	modal := tview.NewModal().
		SetText(a.tr.T("archive.reading", e.Name)).
		AddButtons([]string{a.tr.T("button.cancel")})
	modal.SetTitle(" " + a.tr.T("progress.archiveread") + " ").SetBorder(true)
	modal.SetDoneFunc(func(int, string) { cancel() })
	a.showModal("archiveopen", modal, modal)

	go func() {
		defer cancel()
		last := progressLimiter()
		opts := vfs.Options{OnProgress: func(p vfs.Progress) {
			if !last() {
				return
			}
			a.app.QueueUpdateDraw(func() { modal.SetText(a.progressText(p)) })
		}}
		afs, err := archive.Mount(ctx, host, archivePath, opts)
		a.app.QueueUpdateDraw(func() {
			a.closeModal("archiveopen")
			switch {
			case errors.Is(err, context.Canceled):
				return
			case err != nil:
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("archive.open.error", e.Name, err.Error()))
				return
			}
			if panel.FS() != host || panel.Path() != dir {
				// The panel went somewhere else while the archive was read.
				a.closeAsync(afs)
				return
			}
			a.archives[index] = append(a.archives[index], archiveFrame{host: host, dir: dir, name: e.Name})
			panel.rootUp = true
			if err := panel.SetFS(afs, "/"); err != nil {
				a.showError(err)
			}
			a.updateStatus()
		})
	}()
}

// leaveArchive goes back from an archive to the directory it was opened from.
// Changes that are still waiting are written first.
func (a *App) leaveArchive(index int) {
	stack := a.archives[index]
	if len(stack) == 0 {
		return
	}
	panel := a.panels[index]
	afs, _ := panel.FS().(*archive.FS)
	if afs != nil && afs.Dirty() {
		if err := afs.Flush(context.Background(), vfs.Options{}); err != nil {
			a.showOpError(err)
			return // keep the archive open: the changes are not lost yet
		}
	}
	frame := stack[len(stack)-1]
	a.archives[index] = stack[:len(stack)-1]
	panel.rootUp = len(a.archives[index]) > 0
	if err := panel.SetFSAt(frame.host, frame.dir, frame.name); err != nil {
		a.showError(err)
	}
	if afs != nil {
		a.closeAsync(afs)
	}
	a.updateStatus()
}

// leaveArchives leaves every archive of a panel, for example before it
// connects to a server.
func (a *App) leaveArchives(index int) {
	for len(a.archives[index]) > 0 {
		before := len(a.archives[index])
		a.leaveArchive(index)
		if len(a.archives[index]) == before {
			return // an archive could not be written; stay in it
		}
	}
}

// flushFS writes the changes of an archive file system into the archive. For
// other file systems it does nothing.
func flushFS(ctx context.Context, fsys vfs.FS, opts vfs.Options) error {
	if afs, ok := fsys.(*archive.FS); ok {
		return afs.Flush(ctx, opts)
	}
	return nil
}

// isArchiveFS reports whether fsys is the inside of an archive.
func isArchiveFS(fsys vfs.FS) bool {
	_, ok := fsys.(*archive.FS)
	return ok
}

// flushPanels writes the changes of the archives shown in the panels. It runs
// at the end of a job, in the job's goroutine.
func (a *App) flushPanels(opts vfs.Options) error {
	var first error
	seen := map[vfs.FS]bool{}
	for _, p := range a.panels {
		fsys := p.FS()
		if seen[fsys] {
			continue
		}
		seen[fsys] = true
		// Not cancellable: a half-written change would leave archive and
		// view apart.
		if err := flushFS(context.Background(), fsys, opts); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// closeArchives releases all archives that are open in panels.
func (a *App) closeArchives() {
	for _, p := range a.panels {
		if c, ok := p.FS().(io.Closer); ok && isArchiveFS(p.FS()) {
			_ = c.Close() // leaving the program; the temporary files are the only thing to clean
		}
	}
}

// progressLimiter returns a function that is true at most once per
// progressInterval, so that progress reports do not flood the UI.
func progressLimiter() func() bool {
	var last time.Time
	return func() bool {
		if time.Since(last) < progressInterval {
			return false
		}
		last = time.Now()
		return true
	}
}
