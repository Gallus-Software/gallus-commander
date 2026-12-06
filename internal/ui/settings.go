package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/rivo/tview"

	"guisan/internal/config"
	"guisan/internal/i18n"
)

// indexOf returns the position of v in list, or 0 when it is missing.
func indexOf(list []string, v string) int {
	for i, x := range list {
		if x == v {
			return i
		}
	}
	return 0
}

// showSettings opens the settings dialog (F12).
func (a *App) showSettings() {
	langLabels := make([]string, len(config.Languages))
	for i, l := range config.Languages {
		langLabels[i] = a.tr.T("settings.lang." + l)
	}
	sortLabels := make([]string, len(config.SortKeys))
	for i, k := range config.SortKeys {
		sortLabels[i] = a.tr.T("sort." + k)
	}

	themeLabels := make([]string, len(config.Themes))
	for i, th := range config.Themes {
		themeLabels[i] = a.tr.T("theme." + th)
	}

	form := tview.NewForm()
	form.AddDropDown(a.tr.T("settings.language"), langLabels, indexOf(config.Languages, a.settings.Language), nil)
	form.AddCheckbox(a.tr.T("settings.mouse"), a.settings.Mouse, nil)
	form.AddDropDown(a.tr.T("settings.sort"), sortLabels, indexOf(config.SortKeys, a.settings.SortKey), nil)
	form.AddCheckbox(a.tr.T("settings.sort.reverse"), a.settings.SortReverse, nil)
	form.AddInputField(a.tr.T("settings.editor"), a.settings.Editor, 38, nil, nil)
	form.GetFormItem(4).(*tview.InputField).SetPlaceholder(a.tr.T("settings.editor.hint"))
	form.AddInputField(a.tr.T("settings.archivewarn"), strconv.Itoa(a.settings.ArchiveWarnMB), 8,
		func(_ string, r rune) bool { return r >= '0' && r <= '9' }, nil)
	form.AddDropDown(a.tr.T("settings.theme"), themeLabels, indexOf(config.Themes, a.settings.Theme), nil)

	form.AddButton(a.tr.T("button.save"), func() {
		lang, _ := form.GetFormItem(0).(*tview.DropDown).GetCurrentOption()
		sortKey, _ := form.GetFormItem(2).(*tview.DropDown).GetCurrentOption()
		warn, err := strconv.Atoi(strings.TrimSpace(form.GetFormItem(5).(*tview.InputField).GetText()))
		if err != nil || warn < 0 {
			a.showMessage("error", a.tr.T("error.title"), a.tr.T("settings.badnumber"))
			return
		}
		theme, _ := form.GetFormItem(6).(*tview.DropDown).GetCurrentOption()
		next := config.Settings{
			Theme:         config.Themes[theme],
			ArchiveWarnMB: warn,
			Language:      config.Languages[lang],
			Mouse:         form.GetFormItem(1).(*tview.Checkbox).IsChecked(),
			SortKey:       config.SortKeys[sortKey],
			SortReverse:   form.GetFormItem(3).(*tview.Checkbox).IsChecked(),
			Editor:        strings.TrimSpace(form.GetFormItem(4).(*tview.InputField).GetText()),
		}
		a.closeModal("settings")
		a.applySettings(next)
	})
	form.AddButton(a.tr.T("button.cancel"), func() { a.closeModal("settings") })
	form.SetCancelFunc(func() { a.closeModal("settings") })
	form.SetBorder(true).SetTitle(" " + a.tr.T("settings.title") + " ")
	a.showModal("settings", centered(form, 72, 22), form)
}

// applySettings saves new settings and puts them into effect at once.
func (a *App) applySettings(next config.Settings) {
	if a.settingsPath != "" {
		if err := config.Save(a.settingsPath, next); err != nil {
			a.showMessage("error", a.tr.T("error.title"), a.tr.T("settings.saveerror", err.Error()))
			return
		}
	}
	prev := a.settings
	a.settings = next

	a.app.EnableMouse(next.Mouse)

	if next.Language != prev.Language {
		tr, err := i18n.New(i18n.Resolve(next.Language, getenv))
		if err != nil {
			a.showOpError(fmt.Errorf("switch language: %w", err))
		} else {
			a.tr = tr
			a.fillKeyBar()
			for _, p := range a.panels {
				p.Retranslate(tr)
			}
		}
	}
	if next.Theme != prev.Theme {
		a.applyTheme(next.Theme)
	}
	if next.SortKey != prev.SortKey || next.SortReverse != prev.SortReverse {
		for _, p := range a.panels {
			p.SetDefaultSort(sortKeyFromName(next.SortKey), next.SortReverse)
		}
	}
	a.updateStatus()
}
