package ui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/rivo/tview"

	"guisan/internal/vfs"
)

const progressInterval = 80 * time.Millisecond

// describe names a selection for use in dialog titles and texts.
func (a *App) describe(sel []vfs.Entry) string {
	if len(sel) == 1 {
		return "«" + sel[0].Name + "»"
	}
	return a.tr.T("op.multi", len(sel))
}

// selectionOrMessage returns the selection of the active panel. When it is
// empty, the user is told and nil is returned.
func (a *App) selectionOrMessage() []vfs.Entry {
	sel := a.panels[a.active].Selection()
	if len(sel) == 0 {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("op.nothing"))
		return nil
	}
	return sel
}

// askTransfer asks for the target of a copy (F5), move (F6) or rename
// (Shift+F6) and starts the operation.
func (a *App) askTransfer(move, rename bool) {
	sel := a.selectionOrMessage()
	if sel == nil {
		return
	}
	src := a.panels[a.active]
	dst := a.panels[1-a.active]
	if rename {
		// A rename stays in the directory of the source panel.
		dst = src
	}

	titleKey, initial := "op.copy.title", dst.Path()
	switch {
	case rename:
		titleKey = "op.rename.title"
		if len(sel) == 1 {
			initial = sel[0].Name
		}
	case move:
		titleKey = "op.move.title"
	}
	title := a.tr.T(titleKey, a.describe(sel))

	a.prompt("target", title, a.tr.T("op.target"), initial, func(target string) {
		target = strings.TrimSpace(target)
		if target == "" {
			return
		}
		work := transferWork(move, src.FS(), dst.FS(), src.Path(), dst.Path(), sel, target)
		jobTitle := "progress.copy"
		if move {
			jobTitle = "progress.move"
		}
		a.runJob(jobTitle, src, work)
	})
}

// transferWork returns the background job for a copy or move. All file
// system access, including resolving the target, happens in the job so that
// the user interface never waits for a (possibly remote) file system.
func transferWork(move bool, srcFS, dstFS vfs.FS, srcDir, dstDir string, sel []vfs.Entry, target string) func(context.Context, vfs.Options) (vfs.Result, error) {
	return func(ctx context.Context, opts vfs.Options) (vfs.Result, error) {
		if dstFS.IsAbs(target) {
			target = dstFS.Join(target)
		} else {
			target = dstFS.Join(dstDir, target)
		}
		existing, err := dstFS.Stat(target)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return vfs.Result{}, fmt.Errorf("check target %q: %w", target, err)
		}
		intoDir := err == nil && existing.IsDir

		var items []vfs.Item
		if len(sel) > 1 || intoDir {
			if !intoDir {
				if err := vfs.MkdirAll(dstFS, target, 0o755); err != nil {
					return vfs.Result{}, err
				}
			}
			for _, e := range sel {
				items = append(items, vfs.Item{Src: srcFS.Join(srcDir, e.Name), Dst: dstFS.Join(target, e.Name)})
			}
		} else {
			items = []vfs.Item{{Src: srcFS.Join(srcDir, sel[0].Name), Dst: target}}
		}
		if move {
			return vfs.Move(ctx, srcFS, dstFS, items, opts)
		}
		return vfs.Copy(ctx, srcFS, dstFS, items, opts)
	}
}

// askMkdir asks for a directory name (F7) and creates it.
func (a *App) askMkdir() {
	panel := a.panels[a.active]
	a.prompt("mkdir", a.tr.T("op.mkdir.title"), a.tr.T("op.name"), "", func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		fsys, dir := panel.FS(), panel.Path()
		target := name
		if !fsys.IsAbs(name) {
			target = fsys.Join(dir, name)
		}
		go func() {
			err := vfs.MkdirAll(fsys, target, 0o755)
			if err == nil {
				err = flushFS(context.Background(), fsys, vfs.Options{})
			}
			a.app.QueueUpdateDraw(func() {
				if err != nil {
					a.showOpError(err)
					return
				}
				// Put the cursor on the new directory if it is shown here.
				focus := ""
				if !fsys.IsAbs(name) && !strings.ContainsAny(name, `/\`) {
					focus = name
				}
				if rerr := panel.ReloadAt(focus); rerr != nil {
					a.showError(rerr)
				}
			})
		}()
	})
}

// confirmDelete asks for confirmation (F8) and deletes the selection.
func (a *App) confirmDelete() {
	sel := a.selectionOrMessage()
	if sel == nil {
		return
	}
	panel := a.panels[a.active]
	text := a.tr.T("op.delete.confirm", a.describe(sel))
	for _, e := range sel {
		if e.IsDir && !e.IsSymlink {
			text += "\n" + a.tr.T("op.delete.recursive")
			break
		}
	}
	modal := tview.NewModal().SetText(text).
		AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
	// A stray Enter must not delete anything, so "No" has the focus.
	modal.SetFocus(1)
	modal.SetTitle(" " + a.tr.T("op.delete.title") + " ").SetBorder(true)
	modal.SetDoneFunc(func(index int, _ string) {
		a.closeModal("delete")
		if index != 0 {
			return
		}
		fsys, dir := panel.FS(), panel.Path()
		paths := make([]string, len(sel))
		for i, e := range sel {
			paths[i] = fsys.Join(dir, e.Name)
		}
		a.runJob("progress.delete", panel, func(ctx context.Context, opts vfs.Options) (vfs.Result, error) {
			return vfs.Result{}, vfs.Delete(ctx, fsys, paths, opts)
		})
	})
	a.showModal("delete", modal, modal)
}

// runJob runs work in the background while a progress dialog is shown. The
// dialog offers cancelling. When the job ends, both panels are reloaded.
func (a *App) runJob(titleKey string, source *Panel, work func(context.Context, vfs.Options) (vfs.Result, error)) {
	a.runJobWith(titleKey, "op.skipped", source, work)
}

// runJobWith is runJob with the key of the text that lists skipped entries.
func (a *App) runJobWith(titleKey, skippedKey string, source *Panel, work func(context.Context, vfs.Options) (vfs.Result, error)) {
	ctx, cancel := context.WithCancel(context.Background())

	modal := tview.NewModal().
		SetText(a.progressText(vfs.Progress{})).
		AddButtons([]string{a.tr.T("button.cancel")})
	modal.SetTitle(" " + a.tr.T(titleKey) + " ").SetBorder(true)
	modal.SetDoneFunc(func(int, string) { cancel() })
	a.showModal("progress", modal, modal)

	go func() {
		defer cancel()
		var last time.Time
		opts := vfs.Options{
			OnProgress: func(p vfs.Progress) {
				// Redrawing for every chunk would flood the UI.
				if time.Since(last) < progressInterval {
					return
				}
				last = time.Now()
				a.app.QueueUpdateDraw(func() { modal.SetText(a.progressText(p)) })
			},
			Resolve: func(src, existing vfs.Entry, dstPath string) vfs.Decision {
				return a.askConflict(ctx, src, existing, dstPath)
			},
		}
		res, err := work(ctx, opts)
		// Changes made inside an archive are written once, at the end.
		if ferr := a.flushPanels(opts); ferr != nil && err == nil {
			err = ferr
		}
		a.app.QueueUpdateDraw(func() {
			a.closeModal("conflict")
			a.closeModal("progress")
			a.finishJob(source, res, err, skippedKey)
		})
	}()
}

// finishJob refreshes the panels and reports the outcome of a job.
func (a *App) finishJob(source *Panel, res vfs.Result, err error, skippedKey string) {
	if err == nil {
		source.ClearMarks()
	}
	for _, p := range a.panels {
		if rerr := p.Reload(); rerr != nil {
			a.showError(rerr)
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("op.cancelled"))
	case err != nil:
		a.showOpError(err)
	case len(res.Skipped) > 0:
		a.showMessage("info", a.tr.T("app.title"), a.tr.T(skippedKey, strings.Join(res.Skipped, "\n")))
	}
}

func (a *App) progressText(p vfs.Progress) string {
	const barWidth = 40
	var fraction float64
	var counters string
	switch {
	case p.BytesTotal > 0 && p.FilesTotal == 0:
		// Unpacking a tar stream: the number of entries is not known.
		fraction = float64(p.BytesDone) / float64(p.BytesTotal)
		counters = a.tr.T("progress.bytesonly", p.FilesDone, humanSize(p.BytesDone), humanSize(p.BytesTotal))
	case p.BytesTotal > 0:
		fraction = float64(p.BytesDone) / float64(p.BytesTotal)
		counters = a.tr.T("progress.bytes", p.FilesDone, p.FilesTotal, humanSize(p.BytesDone), humanSize(p.BytesTotal))
	case p.FilesTotal > 0:
		fraction = float64(p.FilesDone) / float64(p.FilesTotal)
		counters = a.tr.T("progress.files", p.FilesDone, p.FilesTotal)
	default:
		counters = a.tr.T("progress.scan")
	}
	return fmt.Sprintf("%s\n\n%s %3d%%\n\n%s",
		shorten(p.Name, barWidth+6), progressBar(fraction, barWidth), int(fraction*100), counters)
}

var conflictDecisions = []vfs.Decision{vfs.Overwrite, vfs.Skip, vfs.OverwriteAll, vfs.SkipAll, vfs.Cancel}

// askConflict is called from the job goroutine. It shows the question in the
// UI and waits for the answer or for the job to be cancelled.
func (a *App) askConflict(ctx context.Context, src, existing vfs.Entry, dstPath string) vfs.Decision {
	answer := make(chan vfs.Decision, 1)
	a.app.QueueUpdateDraw(func() {
		text := a.tr.T("conflict.text", dstPath,
			humanSize(src.Size), src.ModTime.Format("2006-01-02 15:04"),
			humanSize(existing.Size), existing.ModTime.Format("2006-01-02 15:04"))
		modal := tview.NewModal().SetText(text).AddButtons([]string{
			a.tr.T("button.yes"), a.tr.T("button.no"),
			a.tr.T("button.all"), a.tr.T("button.none"), a.tr.T("button.cancel"),
		})
		modal.SetTitle(" " + a.tr.T("conflict.title") + " ").SetBorder(true)
		modal.SetDoneFunc(func(index int, _ string) {
			a.closeModal("conflict")
			if index < 0 || index >= len(conflictDecisions) {
				answer <- vfs.Cancel // Esc
				return
			}
			answer <- conflictDecisions[index]
		})
		a.showModal("conflict", modal, modal)
	})
	select {
	case d := <-answer:
		return d
	case <-ctx.Done():
		return vfs.Cancel
	}
}
