package ui

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/archive"
	"guisan/internal/vfs"
)

// altCommand returns the action that Alt+letter triggers outside the menu
// bar, or nil: Alt+K packs, Alt+X unpacks.
func (a *App) altCommand(ev *tcell.EventKey) func() {
	if ev.Key() != tcell.KeyRune || ev.Modifiers()&tcell.ModAlt == 0 {
		return nil
	}
	switch unicode.ToLower(ev.Rune()) {
	case 'r':
		return a.askAttrs
	case 'k':
		return a.askPack
	case 'x':
		return a.askUnpack
	case 'l':
		return func() { a.toggleLocal(a.active) }
	}
	return nil
}

// defaultArchiveName proposes a name for the archive of a selection.
func defaultArchiveName(sel []vfs.Entry, srcFS vfs.FS, srcDir string) string {
	if len(sel) == 1 {
		name := sel[0].Name
		if !sel[0].IsDir {
			// "report.txt" becomes "report", but ".profile" stays as it is.
			if ext := path.Ext(name); ext != "" && ext != name {
				name = strings.TrimSuffix(name, ext)
			}
		}
		return name
	}
	if base := srcFS.Join(srcDir); base != "" {
		parts := strings.FieldsFunc(base, func(r rune) bool { return r == '/' || r == '\\' })
		if n := len(parts); n > 0 {
			return parts[n-1]
		}
	}
	return "archive"
}

// askPack asks for the name and format of an archive (Alt+K) and packs the
// selection of the active panel into the directory of the other panel.
func (a *App) askPack() {
	sel := a.selectionOrMessage()
	if sel == nil {
		return
	}
	src := a.panels[a.active]
	dst := a.panels[1-a.active]
	srcFS, srcDir := src.FS(), src.Path()
	dstFS, dstDir := dst.FS(), dst.Path()
	names := make([]string, len(sel))
	for i, e := range sel {
		names[i] = e.Name
	}

	t := a.tr.T
	nameLabel, formatLabel := t("archive.name"), t("archive.format")
	formats := make([]string, len(archive.Formats))
	for i, f := range archive.Formats {
		formats[i] = f.Ext()
	}
	const width = 72
	form := tview.NewForm()
	form.AddInputField(nameLabel, defaultArchiveName(sel, srcFS, srcDir), width-8-len([]rune(nameLabel)), nil, nil)
	form.AddDropDown(formatLabel, formats, 0, nil)
	apply := func() {
		name := strings.TrimSpace(form.GetFormItemByLabel(nameLabel).(*tview.InputField).GetText())
		i, _ := form.GetFormItemByLabel(formatLabel).(*tview.DropDown).GetCurrentOption()
		format := archive.Formats[i]
		a.closeModal("pack")
		if name == "" {
			return
		}
		// A name that ends in a known extension decides the format itself.
		if f, ok := archive.Detect(name); ok {
			format = f
		} else {
			name += format.Ext()
		}
		a.runJobWith("progress.pack", "archive.skipped", src, func(ctx context.Context, opts vfs.Options) (vfs.Result, error) {
			target := name
			if !dstFS.IsAbs(name) {
				target = dstFS.Join(dstDir, name)
			}
			return archive.Pack(ctx, srcFS, srcDir, names, dstFS, target, format, opts)
		})
	}
	form.AddButton(t("button.ok"), apply)
	form.AddButton(t("button.cancel"), func() { a.closeModal("pack") })
	form.SetCancelFunc(func() { a.closeModal("pack") })
	form.SetBorder(true).SetTitle(" " + t("archive.pack.title", a.describe(sel)) + " ")
	a.showModal("pack", centered(form, width, 11), form)
}

// askUnpack asks for the target directory (Alt+X) and unpacks the archive
// under the cursor, or the one marked archive, into it.
func (a *App) askUnpack() {
	sel := a.selectionOrMessage()
	if sel == nil {
		return
	}
	if _, ok := archive.Detect(sel[0].Name); len(sel) != 1 || !ok || sel[0].IsDir {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("archive.notarchive"))
		return
	}
	src := a.panels[a.active]
	dst := a.panels[1-a.active]
	srcFS, archivePath := src.FS(), src.FS().Join(src.Path(), sel[0].Name)
	dstFS, dstDir := dst.FS(), dst.Path()

	title := a.tr.T("archive.unpack.title", a.describe(sel))
	a.prompt("unpack", title, a.tr.T("op.target"), dstDir, func(target string) {
		target = strings.TrimSpace(target)
		if target == "" {
			return
		}
		a.runJobWith("progress.unpack", "archive.skipped", src, func(ctx context.Context, opts vfs.Options) (vfs.Result, error) {
			dir := target
			if !dstFS.IsAbs(target) {
				dir = dstFS.Join(dstDir, target)
			}
			if e, err := dstFS.Stat(dir); err == nil && !e.IsDir {
				return vfs.Result{}, errors.New("target " + dir + " is not a directory")
			} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return vfs.Result{}, err
			}
			return archive.Unpack(ctx, srcFS, archivePath, dstFS, dir, opts)
		})
	})
}
