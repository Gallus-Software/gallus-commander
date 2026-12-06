package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Theme holds the colours of the program. Every colour is given with a
// foreground and a background wherever text is drawn: a style without a
// background would show the terminal's own background (black in PuTTY).
type Theme struct {
	PanelBG, PanelFG, DirFG, MarkFG      tcell.Color
	Border, BorderActive, Title          tcell.Color
	CursorBG, CursorFG                   tcell.Color // the cursor in the inactive panel
	CursorActiveBG, CursorActiveFG       tcell.Color // the cursor in the active panel
	BarBG, BarFG, BarKeyBG, BarKeyFG     tcell.Color // function key bar, menu bar, viewer hint
	StatusBG, StatusFG                   tcell.Color
	MenuBG, MenuFG, MenuSelBG, MenuSelFG tcell.Color

	// Dialogs holds the colours of dialogs, forms and lists; nil keeps the
	// defaults of tview.
	Dialogs *tview.Theme
}

// defaultStyles are the colours tview starts with; the classic theme keeps them
// for dialogs.
var defaultStyles = tview.Styles

// colorTag is the tview colour tag for a foreground and background colour.
func colorTag(fg, bg tcell.Color) string { return "[" + fg.String() + ":" + bg.String() + "]" }

// ThemeNames lists the built-in themes in display order. The first is the
// default.
var ThemeNames = []string{"classic", "dark", "light", "mono"}

// builtinTheme returns the theme of that name, or the classic one.
func builtinTheme(name string) Theme {
	switch name {
	case "dark":
		return Theme{
			PanelBG: tcell.ColorBlack, PanelFG: tcell.ColorSilver, DirFG: tcell.ColorAqua, MarkFG: tcell.ColorYellow,
			Border: tcell.ColorGray, BorderActive: tcell.ColorGreen, Title: tcell.ColorWhite,
			CursorBG: tcell.ColorGray, CursorFG: tcell.ColorBlack, CursorActiveBG: tcell.ColorGreen, CursorActiveFG: tcell.ColorBlack,
			BarBG: tcell.ColorGray, BarFG: tcell.ColorBlack, BarKeyBG: tcell.ColorBlack, BarKeyFG: tcell.ColorWhite,
			StatusBG: tcell.ColorBlack, StatusFG: tcell.ColorSilver,
			MenuBG: tcell.ColorGray, MenuFG: tcell.ColorBlack, MenuSelBG: tcell.ColorGreen, MenuSelFG: tcell.ColorBlack,
		}
	case "light":
		return Theme{
			PanelBG: tcell.ColorWhite, PanelFG: tcell.ColorBlack, DirFG: tcell.ColorNavy, MarkFG: tcell.ColorMaroon,
			Border: tcell.ColorGray, BorderActive: tcell.ColorNavy, Title: tcell.ColorBlack,
			CursorBG: tcell.ColorSilver, CursorFG: tcell.ColorBlack, CursorActiveBG: tcell.ColorNavy, CursorActiveFG: tcell.ColorWhite,
			BarBG: tcell.ColorSilver, BarFG: tcell.ColorBlack, BarKeyBG: tcell.ColorNavy, BarKeyFG: tcell.ColorWhite,
			StatusBG: tcell.ColorSilver, StatusFG: tcell.ColorBlack,
			MenuBG: tcell.ColorSilver, MenuFG: tcell.ColorBlack, MenuSelBG: tcell.ColorNavy, MenuSelFG: tcell.ColorWhite,
			Dialogs: &tview.Theme{
				PrimitiveBackgroundColor:    tcell.ColorSilver,
				ContrastBackgroundColor:     tcell.ColorNavy,
				MoreContrastBackgroundColor: tcell.ColorTeal,
				BorderColor:                 tcell.ColorBlack,
				TitleColor:                  tcell.ColorBlack,
				GraphicsColor:               tcell.ColorBlack,
				PrimaryTextColor:            tcell.ColorBlack,
				SecondaryTextColor:          tcell.ColorMaroon,
				TertiaryTextColor:           tcell.ColorGreen,
				InverseTextColor:            tcell.ColorWhite,
				ContrastSecondaryTextColor:  tcell.ColorSilver,
			},
		}
	case "mono":
		return Theme{
			PanelBG: tcell.ColorBlack, PanelFG: tcell.ColorWhite, DirFG: tcell.ColorWhite, MarkFG: tcell.ColorWhite,
			Border: tcell.ColorWhite, BorderActive: tcell.ColorWhite, Title: tcell.ColorWhite,
			CursorBG: tcell.ColorGray, CursorFG: tcell.ColorBlack, CursorActiveBG: tcell.ColorWhite, CursorActiveFG: tcell.ColorBlack,
			BarBG: tcell.ColorWhite, BarFG: tcell.ColorBlack, BarKeyBG: tcell.ColorBlack, BarKeyFG: tcell.ColorWhite,
			StatusBG: tcell.ColorBlack, StatusFG: tcell.ColorWhite,
			MenuBG: tcell.ColorWhite, MenuFG: tcell.ColorBlack, MenuSelBG: tcell.ColorBlack, MenuSelFG: tcell.ColorWhite,
			Dialogs: &tview.Theme{
				PrimitiveBackgroundColor:    tcell.ColorBlack,
				ContrastBackgroundColor:     tcell.ColorGray,
				MoreContrastBackgroundColor: tcell.ColorWhite,
				BorderColor:                 tcell.ColorWhite,
				TitleColor:                  tcell.ColorWhite,
				GraphicsColor:               tcell.ColorWhite,
				PrimaryTextColor:            tcell.ColorWhite,
				SecondaryTextColor:          tcell.ColorWhite,
				TertiaryTextColor:           tcell.ColorWhite,
				InverseTextColor:            tcell.ColorBlack,
				ContrastSecondaryTextColor:  tcell.ColorBlack,
			},
		}
	}
	// classic: the look of the Norton Commander
	return Theme{
		PanelBG: tcell.ColorNavy, PanelFG: tcell.ColorSilver, DirFG: tcell.ColorWhite, MarkFG: tcell.ColorYellow,
		Border: tcell.ColorGray, BorderActive: tcell.ColorAqua, Title: tcell.ColorWhite,
		CursorBG: tcell.ColorGray, CursorFG: tcell.ColorBlack, CursorActiveBG: tcell.ColorTeal, CursorActiveFG: tcell.ColorBlack,
		BarBG: tcell.ColorTeal, BarFG: tcell.ColorBlack, BarKeyBG: tcell.ColorBlack, BarKeyFG: tcell.ColorWhite,
		StatusBG: tcell.ColorBlack, StatusFG: tcell.ColorWhite,
		MenuBG: tcell.ColorTeal, MenuFG: tcell.ColorBlack, MenuSelBG: tcell.ColorWhite, MenuSelFG: tcell.ColorBlack,
	}
}

// themeFields maps the keys of theme.toml to the colours they set.
func themeFields(t *Theme) map[string]*tcell.Color {
	return map[string]*tcell.Color{
		"panel_bg": &t.PanelBG, "panel_fg": &t.PanelFG, "dir_fg": &t.DirFG, "mark_fg": &t.MarkFG,
		"border": &t.Border, "border_active": &t.BorderActive, "title": &t.Title,
		"cursor_bg": &t.CursorBG, "cursor_fg": &t.CursorFG,
		"cursor_active_bg": &t.CursorActiveBG, "cursor_active_fg": &t.CursorActiveFG,
		"bar_bg": &t.BarBG, "bar_fg": &t.BarFG, "bar_key_bg": &t.BarKeyBG, "bar_key_fg": &t.BarKeyFG,
		"status_bg": &t.StatusBG, "status_fg": &t.StatusFG,
		"menu_bg": &t.MenuBG, "menu_fg": &t.MenuFG, "menu_sel_bg": &t.MenuSelBG, "menu_sel_fg": &t.MenuSelFG,
	}
}

// ThemeKeys lists the keys that theme.toml understands, sorted.
func ThemeKeys() []string {
	var t Theme
	var keys []string
	for k := range themeFields(&t) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// themeFor returns the built-in theme of that name with the user's colour
// overrides on top. Colours are names (navy, silver, ...) or #rrggbb. Unknown
// keys and colours are collected in the returned problems and ignored.
func themeFor(name string, overrides map[string]string) (th Theme, problems []string) {
	th = builtinTheme(name)
	fields := themeFields(&th)
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		field, ok := fields[k]
		if !ok {
			problems = append(problems, fmt.Sprintf("unknown key %q", k))
			continue
		}
		c := tcell.GetColor(strings.TrimSpace(overrides[k]))
		if c == tcell.ColorDefault {
			problems = append(problems, fmt.Sprintf("%s: unknown colour %q", k, overrides[k]))
			continue
		}
		*field = c
	}
	return th, problems
}

// setDialogColors gives dialogs, forms and lists the colours of the theme.
func setDialogColors(th Theme) {
	if th.Dialogs != nil {
		tview.Styles = *th.Dialogs
	} else {
		tview.Styles = defaultStyles
	}
}

// applyTheme switches to the named theme (with the user's overrides) at once.
func (a *App) applyTheme(name string) {
	th, problems := themeFor(name, a.themeColors)
	a.theme = th
	setDialogColors(th)
	for _, p := range a.panels {
		p.SetTheme(th)
	}
	a.status.SetBackgroundColor(th.StatusBG)
	a.status.SetTextColor(th.StatusFG)
	a.styleCmdline(a.cmdline)
	a.menuBar.SetBackgroundColor(th.MenuBG)
	a.renderMenuBar()
	a.fillKeyBar()
	if len(problems) > 0 {
		a.showMessage("themeproblems", a.tr.T("error.title"), a.tr.T("theme.problems", strings.Join(problems, "\n")))
	}
}
