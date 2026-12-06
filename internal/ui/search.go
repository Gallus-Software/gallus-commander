package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/search"
	"guisan/internal/vfs"
)

// searchForm remembers the last entries of the search dialog.
type searchForm struct {
	name, text         string
	minSize, maxSize   string
	regex              bool
	nameCase, textCase bool
	flat               bool // do not search subdirectories
	skipHidden         bool
	followLinks        bool
	notContaining      bool
}

// Positions of the items in the search dialog.
const (
	sfStart = iota
	sfName
	sfText
	sfMin
	sfMax
	sfRegex
	sfNameCase
	sfTextCase
	sfRecursive
	sfHidden
	sfLinks
	sfNot
	sfInputs = sfRegex // the items before this one are input fields
)

// parseSizeLimit reads a size such as "500", "10k", "5M" or "2G" (powers of
// 1024). An empty text means no limit.
func parseSizeLimit(text string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, nil
	}
	mult := int64(1)
	switch last := text[len(text)-1]; last {
	case 'k', 'K':
		mult = 1 << 10
	case 'm', 'M':
		mult = 1 << 20
	case 'g', 'G':
		mult = 1 << 30
	}
	if mult > 1 {
		text = strings.TrimSpace(text[:len(text)-1])
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", text)
	}
	return n * mult, nil
}

// askSearch (Ctrl+F) asks what to look for and where, and searches.
func (a *App) askSearch() {
	index := a.active
	panel := a.panels[index]
	t := a.tr.T
	last := a.lastSearch

	const width = 76
	form := tview.NewForm()
	form.SetItemPadding(0)
	fieldWidth := width - 36
	form.AddInputField(t("search.start"), panel.Path(), fieldWidth, nil, nil)
	form.AddInputField(t("search.name"), last.name, fieldWidth, nil, nil)
	form.AddInputField(t("search.text"), last.text, fieldWidth, nil, nil)
	form.AddInputField(t("search.min"), last.minSize, 10, nil, nil)
	form.AddInputField(t("search.max"), last.maxSize, 10, nil, nil)
	form.AddCheckbox(t("search.regex"), last.regex, nil)
	form.AddCheckbox(t("search.namecase"), last.nameCase, nil)
	form.AddCheckbox(t("search.case"), last.textCase, nil)
	form.AddCheckbox(t("search.recursive"), !last.flat, nil)
	form.AddCheckbox(t("search.hidden"), last.skipHidden, nil)
	form.AddCheckbox(t("search.links"), last.followLinks, nil)
	form.AddCheckbox(t("search.not"), last.notContaining, nil)

	input := func(i int) string { return form.GetFormItem(i).(*tview.InputField).GetText() }
	check := func(i int) bool { return form.GetFormItem(i).(*tview.Checkbox).IsChecked() }
	closeForm := func() { a.closeModal("search") }
	start := func() {
		f := searchForm{
			name: input(sfName), text: input(sfText), minSize: input(sfMin), maxSize: input(sfMax),
			regex: check(sfRegex), nameCase: check(sfNameCase), textCase: check(sfTextCase),
			flat: !check(sfRecursive), skipHidden: check(sfHidden), followLinks: check(sfLinks),
			notContaining: check(sfNot),
		}
		a.lastSearch = f
		minSize, err1 := parseSizeLimit(f.minSize)
		maxSize, err2 := parseSizeLimit(f.maxSize)
		if err := errors.Join(err1, err2); err != nil {
			a.showMessage("error", t("error.title"), t("search.badsize"))
			return
		}
		root := strings.TrimSpace(input(sfStart))
		if root == "" {
			root = panel.Path()
		} else if !panel.FS().IsAbs(root) {
			root = panel.FS().Join(panel.Path(), root)
		}
		closeForm()
		a.showSearchResults(index, root, search.Options{
			Name: f.name, Text: f.text, CaseSensitive: f.textCase, NameCase: f.nameCase,
			Regex: f.regex, NotContaining: f.notContaining, NoRecursive: f.flat,
			SkipHidden: f.skipHidden, FollowLinks: f.followLinks, MinSize: minSize, MaxSize: maxSize,
		})
	}
	form.AddButton(t("search.btn.start"), start)
	form.AddButton(t("button.cancel"), closeForm)
	form.SetCancelFunc(closeForm)
	form.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter {
			if item, _ := form.GetFocusedItemIndex(); item >= 0 && item < sfInputs {
				start()
				return nil
			}
		}
		return ev
	})
	form.SetBorder(true).SetTitle(" " + t("search.title") + " ")
	form.SetFocus(sfName)
	a.showModal("search", centered(form, width, 20), form)
}

// showSearchResults runs the search in the background and lists the hits as
// they come in. Enter shows a hit in the panel the search started from.
func (a *App) showSearchResults(index int, root string, opt search.Options) {
	t := a.tr.T
	panel := a.panels[index]
	fsys := panel.FS()

	var hits []search.Result
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + t("search.results", root) + " ")
	status := tview.NewTextView().SetTextAlign(tview.AlignCenter)
	status.SetText(t("search.running"))

	ctx, cancel := context.WithCancel(context.Background())
	closed := false
	closeResults := func() {
		closed = true
		cancel()
		a.closeModal("searchresults")
	}
	show := func() {
		i := list.GetCurrentItem()
		if i < 0 || i >= len(hits) {
			return
		}
		h := hits[i]
		closeResults()
		if err := panel.SetPath(h.Dir, h.Entry.Name); err != nil {
			a.showError(err)
		}
		a.updateStatus()
	}
	again := func() {
		closeResults()
		a.askSearch()
	}

	// current returns the file system, path and entry of the selected hit.
	current := func() (vfs.FS, string, vfs.Entry, bool) {
		i := list.GetCurrentItem()
		if i < 0 || i >= len(hits) {
			return nil, "", vfs.Entry{}, false
		}
		h := hits[i]
		return fsys, fsys.Join(h.Dir, h.Entry.Name), h.Entry, true
	}
	view := func() {
		if f, p, e, ok := current(); ok && !e.IsDir {
			a.viewFile(f, p, e.Name)
		}
	}
	edit := func() {
		if f, p, e, ok := current(); ok && !e.IsDir {
			a.editFile(f, p, e)
		}
	}
	panelize := func() {
		if len(hits) == 0 {
			return
		}
		if isArchiveFS(fsys) {
			a.showMessage("info", t("app.title"), t("search.panelize.archive"))
			return
		}
		found := append([]search.Result(nil), hits...)
		closeResults()
		a.panelize(index, found)
	}

	buttons := tview.NewForm().SetButtonsAlign(tview.AlignCenter)
	buttons.AddButton(t("search.btn.show"), show)
	buttons.AddButton(t("search.btn.view"), view)
	buttons.AddButton(t("search.btn.edit"), edit)
	buttons.AddButton(t("search.btn.panelize"), panelize)
	buttons.AddButton(t("search.btn.again"), again)
	buttons.AddButton(t("search.btn.close"), closeResults)
	buttons.SetCancelFunc(closeResults)

	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(list, 0, 1, true).
		AddItem(status, 1, 0, false).
		AddItem(buttons, 3, 0, false)
	list.SetSelectedFunc(func(int, string, string, rune) { show() })
	list.SetDoneFunc(closeResults)
	list.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyF3:
			view()
			return nil
		case tcell.KeyF4:
			edit()
			return nil
		}
		if ev.Key() == tcell.KeyTab {
			a.app.SetFocus(buttons)
			return nil
		}
		return ev
	})
	buttons.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyUp {
			a.app.SetFocus(list)
			return nil
		}
		return ev
	})
	a.showModal("searchresults", centered(box, 78, 22), list)
	a.modals[len(a.modals)-1].bounds = box

	prefix := root
	go func() {
		stats, err := search.Run(ctx, fsys, root, opt, func(r search.Result) {
			a.app.QueueUpdateDraw(func() {
				if closed {
					return
				}
				hits = append(hits, r)
				name := fsys.Join(r.Dir, r.Entry.Name)
				name = strings.TrimPrefix(strings.TrimPrefix(name, prefix), "/")
				if r.Entry.IsDir {
					name += "/"
				}
				list.AddItem(tview.Escape(name), "", 0, nil)
				status.SetText(t("search.running.n", len(hits)))
			})
		})
		a.app.QueueUpdateDraw(func() {
			if closed {
				return
			}
			switch {
			case err != nil && ctx.Err() == nil:
				status.SetText(t("search.error", err.Error()))
			case err != nil:
				status.SetText(t("search.done", stats.Found, stats.Skipped))
			case stats.Truncated:
				status.SetText(t("search.truncated", stats.Found))
			case stats.Found == 0:
				status.SetText(t("search.none"))
			default:
				status.SetText(t("search.done", stats.Found, stats.Skipped))
			}
		})
	}()
}

// panelize shows the found files as one list in the panel (the list leaves
// with ".." as an archive does).
func (a *App) panelize(index int, hits []search.Result) {
	panel := a.panels[index]
	items := make([]vfs.PanelItem, len(hits))
	for i, h := range hits {
		items[i] = vfs.PanelItem{Dir: h.Dir, Entry: h.Entry}
	}
	host := panel.FS()
	a.archives[index] = append(a.archives[index], archiveFrame{host: host, dir: panel.Path()})
	panel.rootUp = true
	if err := panel.SetFS(vfs.NewPanelized(host, a.tr.T("search.panel.label"), items), "/"); err != nil {
		a.showError(err)
	}
	a.updateStatus()
}
