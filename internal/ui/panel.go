package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/i18n"
	"guisan/internal/vfs"
)

// Panel shows one directory of a file system.
type Panel struct {
	table *tview.Table
	fs    vfs.FS
	tr    *i18n.Translator

	path       string
	parkedHint string      // connection waiting in the background, for the title
	entries    []vfs.Entry // sorted, without the ".." row
	hasUp      bool        // row 0 is the ".." entry
	rootUp     bool        // the top of the file system has a ".." too, which leaves it (archives)
	marked     map[string]bool
	th         Theme
	focused    bool

	sortKey  vfs.SortKey
	sortDesc bool
	search   string

	// onChange is called whenever the status line needs a refresh.
	onChange func()
	// onPattern is called when the user presses + or - (add is true for +).
	onPattern func(add bool)
	// onOpenFile is called when the user opens a file (Enter, double click).
	onOpenFile func(e vfs.Entry)
	// onLeaveRoot is called when ".." is chosen at the top of a file system
	// whose rootUp is set.
	onLeaveRoot func()
	// onError is called when an operation fails and the user must be told.
	onError func(err error)
	// onFocus is called when the panel receives the keyboard focus, also by a
	// mouse click.
	onFocus func()
	// queue runs a function on the UI goroutine and redraws. It is how the
	// result of a background listing is handed back. Without it (in tests
	// of the panel alone) the function runs immediately.
	queue func(func())

	gen        int  // counts loads and file system changes; stale results are dropped
	loading    bool // a background listing is under way
	titleWidth int  // panel width the title was last fitted to
}

func newPanel(fsys vfs.FS, tr *i18n.Translator) *Panel {
	p := &Panel{
		table:  tview.NewTable(),
		fs:     fsys,
		tr:     tr,
		marked: map[string]bool{},
	}
	p.table.SetSelectable(true, false)
	p.table.SetBorder(true)
	p.th = builtinTheme("classic")
	p.restyle()
	p.table.SetTitleAlign(tview.AlignLeft)
	// The title depends on the panel width, which is only known once it is
	// drawn and changes when the terminal is resized.
	p.table.SetDrawFunc(func(_ tcell.Screen, x, y, w, h int) (int, int, int, int) {
		if w != p.titleWidth {
			p.titleWidth = w
			p.updateTitle()
			if p.queue != nil {
				go p.queue(func() {}) // draw again with the fitted title
			}
		}
		return x + 1, y + 1, w - 2, h - 2
	})
	p.table.SetFocusFunc(func() {
		p.focused = true
		p.restyle()
		if p.onFocus != nil {
			p.onFocus()
		}
	})
	// A double click opens the entry, like Enter.
	p.table.SetMouseCapture(func(action tview.MouseAction, ev *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
		// tview calls this filter for every mouse event, wherever it
		// happened, so the position must be checked here.
		if action == tview.MouseLeftDoubleClick && ev != nil && p.table.InRect(ev.Position()) {
			p.enter()
			return action, nil
		}
		return action, ev
	})
	p.table.SetBlurFunc(func() {
		p.focused = false
		p.restyle()
	})
	p.table.SetSelectionChangedFunc(func(int, int) { p.changed() })
	p.table.SetInputCapture(p.handleKey)
	return p
}

// restyle sets the colours of the panel from its theme and focus.
func (p *Panel) restyle() {
	th := p.th
	p.table.SetBackgroundColor(th.PanelBG)
	p.table.SetTitleColor(th.Title)
	if p.focused {
		p.table.SetBorderColor(th.BorderActive)
		p.table.SetSelectedStyle(tcell.StyleDefault.Background(th.CursorActiveBG).Foreground(th.CursorActiveFG))
	} else {
		p.table.SetBorderColor(th.Border)
		p.table.SetSelectedStyle(tcell.StyleDefault.Background(th.CursorBG).Foreground(th.CursorFG))
	}
}

// SetTheme changes the colours and redraws the rows.
func (p *Panel) SetTheme(th Theme) {
	p.th = th
	p.restyle()
	p.render(p.currentName())
}

// Path returns the shown directory.
func (p *Panel) Path() string { return p.path }

// SetPath loads dir. On failure the panel keeps showing the old directory.
// focus names the entry that should receive the cursor.
//
// For a local file system the directory is read at once and errors are
// returned. For a network file system the listing runs in the background,
// the panel shows a loading marker, and errors are reported through onError.
func (p *Panel) SetPath(dir, focus string) error {
	return p.load(dir, focus, false)
}

// SetFS makes the panel show another file system, starting at dir. The
// caller closes the old file system if it needs closing.
func (p *Panel) SetFS(fsys vfs.FS, dir string) error { return p.SetFSAt(fsys, dir, "") }

// SetFSAt is SetFS with the cursor on the entry focus.
func (p *Panel) SetFSAt(fsys vfs.FS, dir, focus string) error {
	p.gen++ // results of listings of the old file system are stale now
	p.fs = fsys
	p.loading = false
	p.path = dir
	p.entries = nil
	p.marked = map[string]bool{}
	p.search = ""
	p.render("")
	return p.load(dir, focus, false)
}

// SetParkedHint shows the name of a connection that waits in the background
// behind the panel; an empty name removes the hint.
func (p *Panel) SetParkedHint(name string) {
	p.parkedHint = name
	p.updateTitle()
}

// FS returns the file system shown in the panel.
func (p *Panel) FS() vfs.FS { return p.fs }

// IsRemote reports whether the panel shows a network file system.
func (p *Panel) IsRemote() bool {
	r, ok := p.fs.(vfs.Remote)
	return ok && r.IsRemote()
}

// Reload re-reads the current directory and keeps cursor and marks.
func (p *Panel) Reload() error { return p.ReloadAt("") }

// ReloadAt re-reads the current directory and puts the cursor on focus. An
// empty focus keeps the cursor on the current entry; when that entry has
// vanished, the cursor stays on the same row.
func (p *Panel) ReloadAt(focus string) error {
	return p.load(p.path, focus, true)
}

// load lists dir and shows the result; see SetPath. With reload set, marks
// and cursor row are kept.
func (p *Panel) load(dir, focus string, reload bool) error {
	if !p.IsRemote() {
		entries, err := p.fs.List(dir)
		if err != nil {
			return fmt.Errorf("open %q: %w", dir, err)
		}
		p.apply(dir, entries, focus, reload)
		return nil
	}

	p.gen++
	gen, fsys := p.gen, p.fs
	p.loading = true
	p.updateTitle()
	go func() {
		entries, err := fsys.List(dir)
		p.enqueue(func() {
			if gen != p.gen {
				return // superseded by a newer load or another file system
			}
			p.loading = false
			p.updateTitle()
			if err != nil {
				p.reportError(fmt.Errorf("open %q: %w", dir, err))
				return
			}
			p.apply(dir, entries, focus, reload)
		})
	}()
	return nil
}

func (p *Panel) enqueue(f func()) {
	if p.queue != nil {
		p.queue(f)
		return
	}
	f()
}

// apply shows a directory listing.
func (p *Panel) apply(dir string, entries []vfs.Entry, focus string, reload bool) {
	if !reload {
		p.path = dir
		p.entries = entries
		p.marked = map[string]bool{}
		p.search = ""
		p.render(focus)
		return
	}
	row, _ := p.table.GetSelection()
	if focus == "" {
		focus = p.currentName()
	}
	p.path = dir
	p.entries = entries
	for name := range p.marked {
		if !p.contains(name) {
			delete(p.marked, name)
		}
	}
	p.render(focus)
	if focus != "" && !p.contains(focus) {
		if last := p.table.GetRowCount() - 1; row > last {
			row = last
		}
		p.table.Select(row, 0)
	}
}

// updateTitle sets the panel title: the host name (for a server), the path
// and the sort order. A path that does not fit is shortened from the left, so
// that the end of the path and the host stay visible.
func (p *Panel) updateTitle() {
	suffix := " " + p.sortIndicator()
	if p.parkedHint != "" {
		suffix += " ⇄ " + p.parkedHint
	}
	if p.loading {
		suffix += " " + p.tr.T("panel.loading")
	}
	prefix, path := "", p.path
	if l, ok := p.fs.(vfs.Labeler); ok {
		prefix = l.Label() + ":"
	}
	width := p.titleWidth
	if width == 0 {
		_, _, width, _ = p.table.GetRect()
	}
	if width > 0 {
		// Two columns for the border and two for the spaces around the title.
		room := width - 4 - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
		if room >= 8 {
			path = shorten(path, room)
		}
	}
	p.table.SetTitle(" " + prefix + path + suffix + " ")
}

// Selection returns the marked entries, or the entry under the cursor when
// nothing is marked. The ".." row is never part of a selection.
func (p *Panel) Selection() []vfs.Entry {
	var out []vfs.Entry
	for _, e := range p.entries {
		if p.marked[e.Name] {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		if e := p.Current(); e != nil {
			out = append(out, *e)
		}
	}
	return out
}

// Entries returns a copy of the listing without the ".." row.
func (p *Panel) Entries() []vfs.Entry { return append([]vfs.Entry(nil), p.entries...) }

// SetMarks marks exactly the named entries.
func (p *Panel) SetMarks(names []string) {
	p.marked = map[string]bool{}
	for _, n := range names {
		if p.contains(n) {
			p.marked[n] = true
		}
	}
	p.render(p.currentName())
}

// ClearMarks removes all marks.
func (p *Panel) ClearMarks() {
	p.marked = map[string]bool{}
	p.render(p.currentName())
}

// SetDefaultSort sets the sort order without reloading, or re-renders when
// the panel already shows a directory.
func (p *Panel) SetDefaultSort(key vfs.SortKey, desc bool) {
	p.sortKey, p.sortDesc = key, desc
	if p.path != "" {
		p.render(p.currentName())
	}
}

// Retranslate re-renders the panel after a language change.
func (p *Panel) Retranslate(tr *i18n.Translator) {
	p.tr = tr
	if p.path != "" {
		p.render(p.currentName())
	}
}

// SetSort changes the sort order. Choosing the active key again reverses it.
func (p *Panel) SetSort(key vfs.SortKey) {
	if key == p.sortKey {
		p.sortDesc = !p.sortDesc
	} else {
		p.sortKey, p.sortDesc = key, false
	}
	focus := ""
	if e := p.Current(); e != nil {
		focus = e.Name
	}
	p.render(focus)
}

// Current returns the entry under the cursor, or nil on the ".." row.
func (p *Panel) Current() *vfs.Entry {
	row, _ := p.table.GetSelection()
	return p.entryAt(row)
}

// MarkPattern marks (add) or unmarks files whose name matches pattern.
// Directories are not affected.
func (p *Panel) MarkPattern(pattern string, add bool) error {
	for _, e := range p.entries {
		if e.IsDir {
			continue
		}
		ok, err := matchPattern(pattern, e.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if add {
			p.marked[e.Name] = true
		} else {
			delete(p.marked, e.Name)
		}
	}
	p.render(p.currentName())
	return nil
}

// StatusText describes the marks or the current entry for the status line.
func (p *Panel) StatusText() string {
	if p.search != "" {
		return p.tr.T("status.search", p.search)
	}
	if len(p.marked) > 0 {
		var total int64
		for _, e := range p.entries {
			// Directory sizes are meaningless here, count files only.
			if p.marked[e.Name] && !e.IsDir {
				total += e.Size
			}
		}
		return p.tr.T("status.marked", len(p.marked), humanSize(total))
	}
	if e := p.Current(); e != nil {
		text := e.Name
		if e.IsSymlink {
			text += " (" + p.tr.T("status.symlink") + ")"
		}
		if e.Mode != 0 {
			text += "  " + modeText(e.Mode)
		}
		return text
	}
	return ""
}

func (p *Panel) handleKey(ev *tcell.EventKey) *tcell.EventKey {
	switch ev.Key() {
	case tcell.KeyEnter:
		p.enter()
		return nil
	case tcell.KeyInsert:
		p.toggleMark()
		return nil
	case tcell.KeyEscape:
		if p.search != "" {
			p.search = ""
			p.changed()
			return nil
		}
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		if p.search != "" {
			_, size := utf8.DecodeLastRuneInString(p.search)
			p.search = p.search[:len(p.search)-size]
			p.searchJump()
			p.changed()
			return nil
		}
		p.goUp()
		return nil
	case tcell.KeyRune:
		r := ev.Rune()
		if p.search == "" && (r == '+' || r == '-') {
			if p.onPattern != nil {
				p.onPattern(r == '+')
			}
			return nil
		}
		if r == ' ' && p.search == "" {
			return nil
		}
		p.search += string(r)
		p.searchJump()
		p.changed()
		return nil
	}
	return ev
}

func (p *Panel) enter() {
	row, _ := p.table.GetSelection()
	if p.hasUp && row == 0 {
		p.goUp()
		return
	}
	e := p.entryAt(row)
	if e == nil {
		return
	}
	if !e.IsDir {
		if p.onOpenFile != nil {
			p.onOpenFile(*e)
		}
		return
	}
	if err := p.SetPath(p.fs.Join(p.path, e.Name), ""); err != nil {
		p.reportError(err)
	}
}

func (p *Panel) goUp() {
	parent := p.fs.Parent(p.path)
	if parent == p.path {
		if p.rootUp && p.onLeaveRoot != nil {
			p.onLeaveRoot()
		}
		return
	}
	// Place the cursor on the directory we just left.
	left := strings.TrimLeft(strings.TrimPrefix(p.path, parent), `/\`)
	if err := p.SetPath(parent, left); err != nil {
		p.reportError(err)
	}
}

func (p *Panel) toggleMark() {
	e := p.Current()
	if e == nil {
		return
	}
	if p.marked[e.Name] {
		delete(p.marked, e.Name)
	} else {
		p.marked[e.Name] = true
	}
	row, _ := p.table.GetSelection()
	p.updateRow(row)
	if row+1 < p.table.GetRowCount() {
		p.table.Select(row+1, 0)
	}
	p.changed()
}

func (p *Panel) searchJump() {
	needle := strings.ToLower(p.search)
	for i, e := range p.entries {
		if strings.HasPrefix(strings.ToLower(e.Name), needle) {
			p.table.Select(i+p.offset(), 0)
			return
		}
	}
}

func (p *Panel) reportError(err error) {
	if p.onError != nil {
		p.onError(err)
	}
}

func (p *Panel) offset() int {
	if p.hasUp {
		return 1
	}
	return 0
}

func (p *Panel) entryAt(row int) *vfs.Entry {
	i := row - p.offset()
	if i < 0 || i >= len(p.entries) {
		return nil
	}
	return &p.entries[i]
}

func (p *Panel) currentName() string {
	if e := p.Current(); e != nil {
		return e.Name
	}
	return ""
}

func (p *Panel) contains(name string) bool {
	for _, e := range p.entries {
		if e.Name == name {
			return true
		}
	}
	return false
}

func (p *Panel) changed() {
	if p.onChange != nil {
		p.onChange()
	}
}

// render sorts the entries and rebuilds the table.
func (p *Panel) render(focus string) {
	vfs.Sort(p.entries, p.sortKey, p.sortDesc)
	p.hasUp = p.rootUp || p.fs.Parent(p.path) != p.path

	p.table.Clear()
	row := 0
	if p.hasUp {
		p.table.SetCell(0, 0, tview.NewTableCell("/..").SetTextColor(p.th.DirFG).SetExpansion(1))
		p.table.SetCell(0, 1, tview.NewTableCell(p.tr.T("dir.marker")).SetTextColor(p.th.DirFG).SetAlign(tview.AlignRight))
		row = 1
	}
	for i := range p.entries {
		p.updateRow(row + i)
	}

	target := 0
	if focus != "" {
		for i, e := range p.entries {
			if e.Name == focus {
				target = i + p.offset()
				break
			}
		}
	}
	p.table.ScrollToBeginning()
	p.table.Select(target, 0)
	p.updateTitle()
	p.changed()
}

func (p *Panel) sortIndicator() string {
	names := map[vfs.SortKey]string{
		vfs.SortName: "sort.name",
		vfs.SortExt:  "sort.ext",
		vfs.SortSize: "sort.size",
		vfs.SortTime: "sort.time",
	}
	arrow := "↑"
	if p.sortDesc {
		arrow = "↓"
	}
	return "[" + p.tr.T(names[p.sortKey]) + arrow + "]"
}

// updateRow fills one table row from the entry it represents.
func (p *Panel) updateRow(row int) {
	e := p.entryAt(row)
	if e == nil {
		return
	}
	color := p.th.PanelFG
	name := e.Name
	size := humanSize(e.Size)
	if e.IsDir {
		color = p.th.DirFG
		name = "/" + name
		size = p.tr.T("dir.marker")
	}
	if p.marked[e.Name] {
		color = p.th.MarkFG
	}
	p.table.SetCell(row, 0, tview.NewTableCell(name).SetTextColor(color).SetExpansion(1))
	p.table.SetCell(row, 1, tview.NewTableCell(size).SetTextColor(color).SetAlign(tview.AlignRight))
	p.table.SetCell(row, 2, tview.NewTableCell(" "+e.ModTime.Format("2006-01-02 15:04")).SetTextColor(color))
}
