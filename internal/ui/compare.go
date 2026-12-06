package ui

import (
	"context"
	"errors"

	"github.com/rivo/tview"

	"guisan/internal/compare"
	"guisan/internal/vfs"
)

// compareDirs (Ctrl+K) asks how to compare, then marks the differences
// between the directories shown in the two panels.
func (a *App) compareDirs() {
	t := a.tr.T
	modal := tview.NewModal().
		SetText(t("compare.ask")).
		AddButtons([]string{t("compare.quick"), t("compare.size"), t("compare.thorough"), t("button.cancel")})
	modal.SetTitle(" " + t("compare.title") + " ").SetBorder(true)
	modal.SetFocus(int(a.compareMethod))
	modal.SetDoneFunc(func(i int, _ string) {
		a.closeModal("compareask")
		if i < 0 || i > int(compare.Thorough) {
			return
		}
		a.compareMethod = compare.Method(i)
		a.runCompare(a.compareMethod)
	})
	a.showModal("compareask", modal, modal)
}

// runCompare compares the two listings with the chosen method. A thorough
// comparison reads files, so it runs in the background and can be cancelled.
func (a *App) runCompare(method compare.Method) {
	left, right := a.panels[0], a.panels[1]
	le, re := left.Entries(), right.Entries()
	if method != compare.Thorough {
		res, _ := compare.Compare(le, re, method, nil)
		a.showCompareResult(res)
		return
	}
	lfs, rfs := left.FS(), right.FS()
	ldir, rdir := left.Path(), right.Path()

	ctx, cancel := context.WithCancel(context.Background())
	modal := tview.NewModal().
		SetText(a.tr.T("compare.running")).
		AddButtons([]string{a.tr.T("button.cancel")})
	modal.SetTitle(" " + a.tr.T("compare.title") + " ").SetBorder(true)
	modal.SetDoneFunc(func(int, string) { cancel() })
	a.showModal("comparerun", modal, modal)

	go func() {
		defer cancel()
		res, err := compare.Compare(le, re, method, func(name string) (bool, error) {
			return sameContent(ctx, lfs, lfs.Join(ldir, name), rfs, rfs.Join(rdir, name))
		})
		a.app.QueueUpdateDraw(func() {
			a.closeModal("comparerun")
			switch {
			case errors.Is(err, context.Canceled):
			case err != nil:
				a.showMessage("error", a.tr.T("error.title"), a.tr.T("op.error", err.Error()))
			default:
				a.showCompareResult(res)
			}
		})
	}()
}

// sameContent reports whether two files hold the same bytes.
func sameContent(ctx context.Context, fa vfs.FS, pa string, fb vfs.FS, pb string) (bool, error) {
	ra, err := fa.Open(pa)
	if err != nil {
		return false, err
	}
	defer ra.Close()
	rb, err := fb.Open(pb)
	if err != nil {
		return false, err
	}
	defer rb.Close()
	return compare.Equal(ctx, ra, rb)
}

func (a *App) showCompareResult(res compare.Result) {
	a.panels[0].SetMarks(res.Left)
	a.panels[1].SetMarks(res.Right)
	a.updateStatus()
	if len(res.Left)+len(res.Right) == 0 {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("compare.same"))
		return
	}
	a.showMessage("info", a.tr.T("app.title"), a.tr.T("compare.result", len(res.Left), len(res.Right)))
}
