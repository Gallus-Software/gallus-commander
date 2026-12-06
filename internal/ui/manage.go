package ui

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/connections"
	"guisan/internal/secrets"
)

// protocols lists the choices of the protocol drop-down, in order.
var protocols = []connections.Protocol{connections.SFTP, connections.FTP, connections.FTPS, connections.SMB, connections.WebDAV, connections.WebDAVS}

func protocolName(p connections.Protocol) string { return strings.ToUpper(string(p)) }

// connectionLabel is the text of a row in the connection list.
func connectionLabel(c connections.Connection) string {
	who := c.Host
	if c.User != "" {
		who = c.User + "@" + c.Host
	}
	if c.Port != 0 && c.Port != connections.DefaultPort(c.Protocol) {
		who += ":" + strconv.Itoa(c.Port)
	}
	return fmt.Sprintf("%-22s %-5s %s", tview.Escape(c.Name), protocolName(c.Protocol), tview.Escape(who))
}

// showConnections is the connection manager: the saved connections with
// buttons to open, add, change, copy and delete them. The chosen connection
// opens in the panel that was active when the manager was called.
func (a *App) showConnections() { a.showConnectionsSelecting("") }

func (a *App) showConnectionsSelecting(selectID string) {
	index := a.active
	conns := a.conns.List()

	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + a.tr.T("connections.title") + " ")
	for _, c := range conns {
		list.AddItem(connectionLabel(c), "", 0, nil)
	}
	for i, c := range conns {
		if c.ID == selectID {
			list.SetCurrentItem(i)
		}
	}
	current := func() (connections.Connection, bool) {
		i := list.GetCurrentItem()
		if i < 0 || i >= len(conns) {
			return connections.Connection{}, false
		}
		return conns[i], true
	}

	closeThen := func(next func(connections.Connection, bool)) func() {
		return func() {
			c, ok := current()
			a.closeModal("connections")
			next(c, ok)
		}
	}
	connect := closeThen(func(c connections.Connection, ok bool) {
		if ok {
			a.connectPanel(index, connectRequest{conn: c, saved: true})
		}
	})
	create := closeThen(func(connections.Connection, bool) { a.showConnectionForm(index, nil) })
	edit := closeThen(func(c connections.Connection, ok bool) {
		if ok {
			a.showConnectionForm(index, &c)
		} else {
			a.showConnectionsSelecting("")
		}
	})
	duplicate := func() {
		c, ok := current()
		if !ok {
			return
		}
		cp, err := a.conns.Duplicate(c.ID, a.tr.T("connections.copy"))
		if err != nil {
			a.showMessage("error", a.tr.T("error.title"), a.tr.T("connections.save.error", err.Error()))
			return
		}
		from, to := c.SecretKey(), cp.SecretKey()
		a.secretsAsync(func(s secrets.Store) error {
			secret, err := s.Get(from)
			if errors.Is(err, secrets.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			return s.Set(to, secret)
		})
		a.closeModal("connections")
		a.showConnectionsSelecting(cp.ID)
	}
	remove := func() {
		c, ok := current()
		if !ok {
			return
		}
		a.closeModal("connections")
		modal := tview.NewModal().
			SetText(a.tr.T("connections.delete.confirm", c.Name)).
			AddButtons([]string{a.tr.T("button.yes"), a.tr.T("button.no")})
		modal.SetFocus(1)
		modal.SetDoneFunc(func(i int, _ string) {
			a.closeModal("connectionsdelete")
			if i == 0 {
				if err := a.conns.Delete(c.ID); err != nil {
					a.showMessage("error", a.tr.T("error.title"), a.tr.T("connections.save.error", err.Error()))
				} else {
					key := c.SecretKey()
					a.secretsAsync(func(s secrets.Store) error { return s.Delete(key) })
				}
			}
			a.showConnectionsSelecting("")
		})
		a.showModal("connectionsdelete", modal, modal)
	}
	closeManager := func() { a.closeModal("connections") }

	buttons := tview.NewForm().SetButtonsAlign(tview.AlignCenter)
	buttons.AddButton(a.tr.T("connections.btn.connect"), connect)
	buttons.AddButton(a.tr.T("connections.btn.new"), create)
	buttons.AddButton(a.tr.T("connections.btn.edit"), edit)
	buttons.AddButton(a.tr.T("connections.btn.copy"), duplicate)
	buttons.AddButton(a.tr.T("connections.btn.delete"), remove)
	buttons.AddButton(a.tr.T("connections.btn.close"), closeManager)
	buttons.SetCancelFunc(closeManager)

	hint := tview.NewTextView().SetTextAlign(tview.AlignCenter)
	if len(conns) == 0 {
		hint.SetText(a.tr.T("connections.empty"))
	} else {
		hint.SetText(a.tr.T("connections.hint"))
	}
	hint.SetWordWrap(true)

	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(list, 0, 1, true).
		AddItem(hint, 2, 0, false).
		AddItem(buttons, 3, 0, false)

	list.SetSelectedFunc(func(int, string, string, rune) { connect() })
	list.SetDoneFunc(closeManager)
	list.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyInsert:
			create()
		case tcell.KeyF4:
			edit()
		case tcell.KeyF5:
			duplicate()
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

	height := min(max(len(conns), 3)+9, 22)
	a.showModal("connections", centered(box, 78, height), list)
	a.modals[len(a.modals)-1].bounds = box
}

// showConnectionForm is the form to add a connection (edit == nil) or change
// one. The buttons connect, save, or cancel.
func (a *App) showConnectionForm(index int, edit *connections.Connection) {
	t := a.tr.T
	c := connections.Connection{Protocol: connections.SFTP, Auth: connections.AuthPassword}
	if edit != nil {
		c = *edit
	}
	isNew := edit == nil

	protoNames := make([]string, len(protocols))
	protoIndex := 0
	for i, p := range protocols {
		protoNames[i] = protocolName(p)
		if p == c.Protocol {
			protoIndex = i
		}
	}
	authIndex := 0
	if c.Auth == connections.AuthKey {
		authIndex = 1
	}
	port := ""
	if c.Port != 0 {
		port = strconv.Itoa(c.Port)
	}
	passwordLabel := t("connect.password.new")
	if !isNew {
		passwordLabel = t("connect.password.keep")
	}

	form := tview.NewForm().SetItemPadding(0)
	ready := false // the drop-down callbacks fire while the form is built
	prevProto := c.Protocol

	text := func(label string) string {
		return strings.TrimSpace(form.GetFormItemByLabel(label).(*tview.InputField).GetText())
	}
	setText := func(label, value string) { form.GetFormItemByLabel(label).(*tview.InputField).SetText(value) }

	form.AddInputField(t("connect.name"), c.Name, 32, nil, nil)
	form.AddDropDown(t("connect.protocol"), protoNames, protoIndex, func(_ string, i int) {
		if !ready {
			return
		}
		next := protocols[i]
		// A port that still is the default of the old protocol follows the change.
		if p := text(t("connect.port")); p == "" || p == strconv.Itoa(connections.DefaultPort(prevProto)) {
			setText(t("connect.port"), strconv.Itoa(connections.DefaultPort(next)))
		}
		if next != connections.SFTP {
			form.GetFormItemByLabel(t("connect.auth")).(*tview.DropDown).SetCurrentOption(0)
		}
		prevProto = next
	})
	form.AddInputField(t("connect.host"), c.Host, 0, nil, nil)
	form.AddInputField(t("connect.port"), port, 8, func(_ string, r rune) bool { return r >= '0' && r <= '9' }, nil)
	form.AddInputField(t("connect.user"), c.User, 30, nil, nil)
	form.AddDropDown(t("connect.auth"), []string{t("connect.auth.password"), t("connect.auth.key")}, authIndex, nil)
	form.AddInputField(t("connect.keyfile"), c.KeyFile, 0, nil, nil)
	form.AddPasswordField(passwordLabel, "", 30, '*', nil)
	form.AddInputField(t("connect.startdir"), c.StartDir, 0, nil, nil)
	form.AddInputField(t("connect.sftpcmd"), c.SFTPCommand, 0, nil, nil)
	if isNew {
		form.AddCheckbox(t("connect.saveconn"), true, nil)
	}
	form.AddCheckbox(t("connect.savepw"), true, nil)
	ready = true
	if isNew && port == "" {
		setText(t("connect.port"), strconv.Itoa(connections.DefaultPort(c.Protocol)))
	}

	// build reads the form into a connection and checks it.
	build := func(needName bool) (connections.Connection, string, bool, bool) {
		out := c
		out.Name = text(t("connect.name"))
		out.Protocol = protocols[mustDropDown(form, t("connect.protocol"))]
		out.Host = text(t("connect.host"))
		out.User = text(t("connect.user"))
		out.StartDir = text(t("connect.startdir"))
		out.SFTPCommand = text(t("connect.sftpcmd"))
		if out.Protocol != connections.SFTP {
			out.SFTPCommand = ""
		}
		out.KeyFile = text(t("connect.keyfile"))
		out.Auth = connections.AuthPassword
		if mustDropDown(form, t("connect.auth")) == 1 && out.Protocol == connections.SFTP {
			out.Auth = connections.AuthKey
		}
		if out.Auth != connections.AuthKey {
			out.KeyFile = ""
		}
		out.Port = 0
		if p := text(t("connect.port")); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				a.showMessage("error", t("error.title"), t("connect.badport"))
				return out, "", false, false
			}
			out.Port = n
		}
		switch {
		case needName && out.Name == "":
			a.showMessage("error", t("error.title"), t("connect.noname"))
			return out, "", false, false
		case out.Host == "":
			a.showMessage("error", t("error.title"), t("connect.nohost"))
			return out, "", false, false
		case out.Protocol == connections.SMB && func() bool { s, _ := out.SMBTarget(); return s == "" }():
			a.showMessage("error", t("error.title"), t("connect.noshare"))
			return out, "", false, false
		case out.Auth == connections.AuthKey && out.KeyFile == "":
			a.showMessage("error", t("error.title"), t("connect.badkey"))
			return out, "", false, false
		}
		// The password is taken as typed, without trimming.
		password := form.GetFormItemByLabel(passwordLabel).(*tview.InputField).GetText()
		savePw := form.GetFormItemByLabel(t("connect.savepw")).(*tview.Checkbox).IsChecked()
		return out, password, savePw, true
	}
	saveConn := func(conn connections.Connection) (connections.Connection, bool) {
		if conn.Name == "" {
			conn.Name = conn.Host
		}
		saved, err := a.conns.Save(conn)
		switch {
		case errors.Is(err, connections.ErrDuplicateName):
			a.showMessage("error", t("error.title"), t("connections.name.taken"))
			return saved, false
		case err != nil:
			a.showMessage("error", t("error.title"), t("connections.save.error", err.Error()))
			return saved, false
		}
		return saved, true
	}

	closeForm := func() { a.closeModal("connectform") }
	save := func() {
		conn, password, savePw, ok := build(true)
		if !ok {
			return
		}
		saved, ok := saveConn(conn)
		if !ok {
			return
		}
		key := saved.SecretKey()
		switch {
		case password != "" && savePw:
			a.secretsAsync(func(s secrets.Store) error { return s.Set(key, password) })
		case !savePw:
			a.secretsAsync(func(s secrets.Store) error { return s.Delete(key) })
		}
		closeForm()
		a.showConnectionsSelecting(saved.ID)
	}
	connect := func() {
		saveIt := !isNew
		if isNew {
			saveIt = form.GetFormItemByLabel(t("connect.saveconn")).(*tview.Checkbox).IsChecked()
		}
		conn, password, savePw, ok := build(saveIt)
		if !ok {
			return
		}
		req := connectRequest{conn: conn, password: password, hasPassword: password != "", savePassword: savePw}
		if saveIt {
			saved, ok := saveConn(conn)
			if !ok {
				return
			}
			req.conn, req.saved = saved, true
			if !savePw {
				key := saved.SecretKey()
				a.secretsAsync(func(s secrets.Store) error { return s.Delete(key) })
			}
		}
		if req.conn.Name == "" {
			req.conn.Name = req.conn.Host
		}
		closeForm()
		a.connectPanel(index, req)
	}
	cancel := func() {
		closeForm()
		selectID := ""
		if edit != nil {
			selectID = edit.ID
		}
		a.showConnectionsSelecting(selectID)
	}

	form.AddButton(t("connect.button"), connect)
	form.AddButton(t("button.save"), save)
	form.AddButton(t("button.cancel"), cancel)
	form.SetCancelFunc(cancel)
	title := t("connections.form.new")
	if !isNew {
		title = t("connections.form.edit")
	}
	form.SetBorder(true).SetTitle(" " + title + " ")
	rows := 11
	if isNew {
		rows = 12
	}
	formWidth := min(110, max(78, a.barWidth()-4))
	formWidth = min(formWidth, max(40, a.barWidth()))
	a.showModal("connectform", centered(form, formWidth, rows+6), form)
}

func mustDropDown(form *tview.Form, label string) int {
	i, _ := form.GetFormItemByLabel(label).(*tview.DropDown).GetCurrentOption()
	return i
}
