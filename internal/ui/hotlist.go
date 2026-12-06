package ui

import (
	"fmt"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/connections"
	"guisan/internal/hotlist"
	"guisan/internal/vfs"
)

// hotlistPlace describes where a panel is: on this computer (conn is empty)
// or on a saved connection.
type hotlistPlace struct {
	conn string
	path string
}

// placeOf returns the location of a panel for the hotlist. Inside an archive
// the place is the directory that holds the archive.
func (a *App) placeOf(index int) (hotlistPlace, error) {
	fsys, path := a.panels[index].FS(), a.panels[index].Path()
	if frames := a.archives[index]; len(frames) > 0 {
		fsys, path = frames[0].host, frames[0].dir
	}
	if !isRemoteFS(fsys) {
		return hotlistPlace{path: path}, nil
	}
	label := labelOf(fsys)
	if c, ok := a.connectionByLabel(label); ok {
		return hotlistPlace{conn: c.ID, path: path}, nil
	}
	return hotlistPlace{}, fmt.Errorf("%s", a.tr.T("hotlist.unsaved", label))
}

// isRemoteFS reports whether fsys is a network file system.
func isRemoteFS(fsys vfs.FS) bool {
	r, ok := fsys.(vfs.Remote)
	return ok && r.IsRemote()
}

// connectionByLabel finds the saved connection that gives user@host.
func (a *App) connectionByLabel(label string) (connections.Connection, bool) {
	for _, c := range a.conns.List() {
		if c.Label() == label {
			return c, true
		}
	}
	return connections.Connection{}, false
}

func (a *App) hotlistLabel(e hotlist.Entry) string {
	where := a.tr.T("hotlist.local")
	if e.Connection != "" {
		where = "?"
		if c, err := a.conns.Get(e.Connection); err == nil {
			where = c.Name
		}
	}
	return fmt.Sprintf("%-20s %-16s %s", tview.Escape(e.Name), tview.Escape(where), tview.Escape(e.Path))
}

// showHotlist (Ctrl+D) lists the favourite directories. Enter opens one in the
// panel that was active when the list was called.
func (a *App) showHotlist() { a.showHotlistSelecting(a.active, "") }

func (a *App) showHotlistSelecting(index int, selectID string) {
	entries := a.hotlist.List()
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + a.tr.T("hotlist.title") + " ")
	for i, e := range entries {
		list.AddItem(a.hotlistLabel(e), "", 0, nil)
		if e.ID == selectID {
			list.SetCurrentItem(i)
		}
	}
	current := func() (hotlist.Entry, bool) {
		i := list.GetCurrentItem()
		if i < 0 || i >= len(entries) {
			return hotlist.Entry{}, false
		}
		return entries[i], true
	}
	fail := func(err error) {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("hotlist.error", err.Error()))
	}
	closeList := func() { a.closeModal("hotlist") }

	open := func() {
		e, ok := current()
		if !ok {
			return
		}
		closeList()
		a.openHotlistEntry(index, e)
	}
	add := func() {
		place, err := a.placeOf(index)
		if err != nil {
			closeList()
			a.showMessage("error", a.tr.T("error.title"), err.Error())
			return
		}
		closeList()
		a.prompt("hotlistname", a.tr.T("hotlist.add.title"), a.tr.T("hotlist.name"), baseName(place.path), func(name string) {
			e, err := a.hotlist.Add(hotlist.Entry{Name: name, Connection: place.conn, Path: place.path})
			if err != nil {
				fail(err)
				return
			}
			a.showHotlistSelecting(index, e.ID)
		})
	}
	rename := func() {
		e, ok := current()
		if !ok {
			return
		}
		closeList()
		a.prompt("hotlistname", a.tr.T("hotlist.rename.title"), a.tr.T("hotlist.name"), e.Name, func(name string) {
			if err := a.hotlist.Rename(e.ID, name); err != nil {
				fail(err)
				return
			}
			a.showHotlistSelecting(index, e.ID)
		})
	}
	remove := func() {
		e, ok := current()
		if !ok {
			return
		}
		closeList()
		modal := tview.NewModal().
			SetText(a.tr.T("hotlist.delete.confirm", e.Name)).
			AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
		modal.SetFocus(1)
		modal.SetDoneFunc(func(i int, _ string) {
			a.closeModal("hotlistdelete")
			if i == 0 {
				if err := a.hotlist.Remove(e.ID); err != nil {
					fail(err)
					return
				}
			}
			a.showHotlistSelecting(index, "")
		})
		a.showModal("hotlistdelete", modal, modal)
	}

	buttons := tview.NewForm().SetButtonsAlign(tview.AlignCenter)
	buttons.AddButton(a.tr.T("hotlist.btn.go"), open)
	buttons.AddButton(a.tr.T("hotlist.btn.add"), add)
	buttons.AddButton(a.tr.T("hotlist.btn.rename"), rename)
	buttons.AddButton(a.tr.T("hotlist.btn.delete"), remove)
	buttons.AddButton(a.tr.T("hotlist.btn.close"), closeList)
	buttons.SetCancelFunc(closeList)

	hint := tview.NewTextView().SetTextAlign(tview.AlignCenter)
	if len(entries) == 0 {
		hint.SetText(a.tr.T("hotlist.empty"))
	} else {
		hint.SetText(a.tr.T("hotlist.hint"))
	}
	hint.SetWordWrap(true)

	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(list, 0, 1, true).
		AddItem(hint, 2, 0, false).
		AddItem(buttons, 3, 0, false)

	list.SetSelectedFunc(func(int, string, string, rune) { open() })
	list.SetDoneFunc(closeList)
	list.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyInsert:
			add()
		case tcell.KeyF4:
			rename()
		case tcell.KeyDelete, tcell.KeyF8:
			remove()
		case tcell.KeyTab:
			a.app.SetFocus(buttons)
		default:
			return ev
		}
		return nil
	})
	buttons.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyUp {
			a.app.SetFocus(list)
			return nil
		}
		return ev
	})

	height := min(max(len(entries), 3)+9, 22)
	a.showModal("hotlist", centered(box, 78, height), list)
	a.modals[len(a.modals)-1].bounds = box
}

// openHotlistEntry shows a favourite in the panel with the given index. A
// connection that is open in that panel, or parked behind it, is reused.
func (a *App) openHotlistEntry(index int, e hotlist.Entry) {
	panel := a.panels[index]
	goTo := func() {
		if err := panel.SetPath(e.Path, ""); err != nil {
			a.showError(err)
		}
		a.updateStatus()
	}

	if e.Connection == "" {
		a.leaveArchives(index)
		if panel.IsRemote() {
			a.toggleLocal(index) // parks the connection and shows the local side
		}
		goTo()
		return
	}

	c, err := a.conns.Get(e.Connection)
	if err != nil {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("hotlist.noconn", e.Name))
		return
	}
	label := c.Label()
	switch {
	case panel.IsRemote() && labelOf(panel.FS()) == label:
		a.leaveArchives(index)
		goTo()
	case a.parked[index].fs != nil && labelOf(a.parked[index].fs) == label:
		a.leaveArchives(index)
		if panel.IsRemote() {
			// Another connection is shown; the parked one stays out of reach.
			a.dropParked(index)
			a.connectPanel(index, connectRequest{conn: c, saved: true, startPath: e.Path})
			return
		}
		a.toggleLocal(index)
		goTo()
	default:
		a.connectPanel(index, connectRequest{conn: c, saved: true, startPath: e.Path})
	}
}

// baseName is the last element of a slash path, or the path itself for "/".
func baseName(p string) string {
	for len(p) > 1 && p[len(p)-1] == '/' {
		p = p[:len(p)-1]
	}
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' && i < len(p)-1 {
			return p[i+1:]
		}
	}
	return p
}
