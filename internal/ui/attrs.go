package ui

import (
	"context"
	"io/fs"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/vfs"
)

// askAttrs opens the dialog for permissions and owner (Alt+R) for the
// selection of the active panel.
func (a *App) askAttrs() {
	sel := a.selectionOrMessage()
	if sel == nil {
		return
	}
	panel := a.panels[a.active]
	fsys, dir := panel.FS(), panel.Path()
	_, canMode := fsys.(vfs.Chmoder)
	chown, canOwn := fsys.(vfs.Chowner)
	if !canMode && !canOwn {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("attrs.unsupported"))
		return
	}
	first := sel[0]
	// Names of the owner may have to be read from the server: not in the UI thread.
	go func() {
		owner, group := "", ""
		if canOwn && first.HasOwner {
			owner, group = chown.UserName(first.UID), chown.GroupName(first.GID)
		}
		a.app.QueueUpdateDraw(func() { a.showAttrs(sel, panel, fsys, dir, canMode, canOwn, owner, group) })
	}()
}

func (a *App) showAttrs(sel []vfs.Entry, panel *Panel, fsys vfs.FS, dir string, canMode, canOwn bool, owner, group string) {
	t := a.tr.T
	first := sel[0]
	hasDir := false
	for _, e := range sel {
		if e.IsDir && !e.IsSymlink {
			hasDir = true
		}
	}

	form := tview.NewForm()
	modeLabel, symLabel := t("attrs.mode"), t("attrs.symbolic")
	ownerLabel, groupLabel, recLabel := t("attrs.owner"), t("attrs.group"), t("attrs.recursive")
	startMode := vfs.FormatMode(first.Mode)
	if canMode {
		form.AddInputField(modeLabel, startMode, 6, func(_ string, r rune) bool { return r >= '0' && r <= '7' }, func(text string) {
			show := "?"
			if m, err := vfs.ParseMode(text); err == nil {
				show = vfs.SymbolicMode(m)
			}
			form.GetFormItemByLabel(symLabel).(*tview.TextView).SetText(show)
		})
		form.AddTextView(symLabel, vfs.SymbolicMode(first.Mode), 12, 1, false, false)
	}
	if canOwn {
		form.AddInputField(ownerLabel, owner, 24, nil, nil)
		form.AddInputField(groupLabel, group, 24, nil, nil)
	}
	if hasDir {
		form.AddCheckbox(recLabel, false, nil)
	}

	apply := func() {
		var spec vfs.AttrSpec
		var ownerName, groupName string
		if canMode {
			text := strings.TrimSpace(form.GetFormItemByLabel(modeLabel).(*tview.InputField).GetText())
			if text != startMode {
				m, err := vfs.ParseMode(text)
				if err != nil {
					a.showMessage("error", t("error.title"), t("attrs.badmode"))
					return
				}
				spec.Mode = &m
			}
		}
		if canOwn {
			if v := strings.TrimSpace(form.GetFormItemByLabel(ownerLabel).(*tview.InputField).GetText()); v != "" && v != owner {
				ownerName = v
			}
			if v := strings.TrimSpace(form.GetFormItemByLabel(groupLabel).(*tview.InputField).GetText()); v != "" && v != group {
				groupName = v
			}
		}
		if hasDir {
			spec.Recursive = form.GetFormItemByLabel(recLabel).(*tview.Checkbox).IsChecked()
		}
		if spec.Mode == nil && ownerName == "" && groupName == "" {
			a.closeModal("attrs")
			return // nothing changed
		}
		a.closeModal("attrs")
		paths := make([]string, len(sel))
		for i, e := range sel {
			paths[i] = fsys.Join(dir, e.Name)
		}
		a.runJobWith("progress.attrs", "op.skipped", panel, func(ctx context.Context, opts vfs.Options) (vfs.Result, error) {
			// Looking up names can ask the server, so it happens here.
			if chown, ok := fsys.(vfs.Chowner); ok {
				if ownerName != "" {
					id, err := chown.LookupUser(ownerName)
					if err != nil {
						return vfs.Result{}, err
					}
					spec.UID = &id
				}
				if groupName != "" {
					id, err := chown.LookupGroup(groupName)
					if err != nil {
						return vfs.Result{}, err
					}
					spec.GID = &id
				}
			}
			return vfs.SetAttrs(ctx, fsys, paths, spec, opts)
		})
	}

	form.AddButton(t("button.ok"), apply)
	form.AddButton(t("button.cancel"), func() { a.closeModal("attrs") })
	form.SetCancelFunc(func() { a.closeModal("attrs") })
	form.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter {
			if item, _ := form.GetFocusedItemIndex(); item >= 0 {
				if _, isCheck := form.GetFormItem(item).(*tview.Checkbox); !isCheck {
					apply()
					return nil
				}
			}
		}
		return ev
	})
	height := 6
	if canMode {
		height += 2
	}
	if canOwn {
		height += 2
	}
	if hasDir {
		height++
	}
	form.SetBorder(true).SetTitle(" " + t("attrs.title", a.describe(sel)) + " ")
	a.showModal("attrs", centered(form, 60, height+2), form)
}

// modeText describes the permissions of an entry for the status line.
func modeText(m fs.FileMode) string {
	return vfs.SymbolicMode(m) + " (" + vfs.FormatMode(m) + ")"
}
