package ui

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/rivo/tview"

	"guisan/internal/archive"
	"guisan/internal/custom"
	"guisan/internal/vfs"
)

// Names of the files in the configuration directory that users edit by hand.
const (
	userMenuFile  = "menu.toml"
	fileTypesFile = "filetypes.toml"
	themeFile     = "theme.toml"
)

const sampleMenu = `# User menu (Ctrl+U). One [[entry]] per line of the menu.
#   key     one character that runs the entry at once (optional)
#   title   the text in the menu
#   command runs in a shell in the directory of the active panel
# Macros: %f file under the cursor, %s marked files (or the file under the
# cursor), %d directory, %D directory of the other panel, %F file under the
# cursor in the other panel, %b file name without extension, %e extension,
# %% a percent sign. Names are quoted for the shell.

[[entry]]
key = "t"
title = "Pack the file with tar and gzip"
command = "tar czf %b.tar.gz %f"

[[entry]]
key = "d"
title = "Show the size of the marked files"
command = "du -sh %s"
`

const sampleFileTypes = `# Actions for file types. The first [[type]] whose match fits the file name wins.
#   match   name patterns separated by ";" (* and ? work, case does not matter)
#   open    runs when Enter is pressed on the file
#   view    runs instead of the internal viewer (F3)
# The commands run in a shell on this computer. Macros as in menu.toml.

[[type]]
match = "*.pdf"
open = "xdg-open %f"

[[type]]
match = "*.png;*.jpg;*.jpeg;*.gif"
open = "xdg-open %f"

[[type]]
match = "*.sh"
open = "sh %f"
`

// customPath is the path of one of the user's own files, or "" without a
// configuration directory.
func (a *App) customPath(name string) string {
	if a.customDir == "" {
		return ""
	}
	return filepath.Join(a.customDir, name)
}

// editCustomFile opens one of the user's own files in the editor and creates
// it with a sample when it does not exist yet.
func (a *App) editCustomFile(name, sample string) {
	p := a.customPath(name)
	if p == "" {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("custom.nodir"))
		return
	}
	if _, err := custom.CreateIfMissing(p, sample); err != nil {
		a.showOpError(err)
		return
	}
	fsys := vfs.NewLocal()
	e, err := fsys.Stat(p)
	if err != nil {
		a.showOpError(err)
		return
	}
	a.editFile(fsys, p, e)
}

// runShellLine runs a command line with its macros in the directory of the
// active panel, on this computer.
func (a *App) runShellLine(line string) {
	dir, ok := a.localDirOrMessage()
	if !ok {
		return
	}
	a.afterCommand(runInTerminal(a, dir, []string{"sh", "-c", expandMacros(line, a.macros())}, true))
}

// showUserMenu (Ctrl+U) lists the entries of menu.toml.
func (a *App) showUserMenu() {
	t := a.tr.T
	entries, err := custom.LoadMenu(a.customPath(userMenuFile))
	if err != nil {
		a.showMessage("error", t("error.title"), t("custom.loaderror", err.Error()))
		return
	}
	list := tview.NewList().ShowSecondaryText(false)
	list.SetBorder(true).SetTitle(" " + t("usermenu.title") + " ")
	closeMenu := func() { a.closeModal("usermenu") }
	run := func(e custom.MenuEntry) {
		closeMenu()
		a.runShellLine(e.Command)
	}
	width := utf8.RuneCountInString(t("usermenu.edit")) + 8
	for _, e := range entries {
		e := e
		var shortcut rune
		if r, _ := utf8.DecodeRuneInString(e.Key); r != utf8.RuneError {
			shortcut = r
		}
		list.AddItem(e.Title, "", shortcut, func() { run(e) })
		width = max(width, utf8.RuneCountInString(e.Title)+8)
	}
	list.AddItem(t("usermenu.edit"), "", 'e'+0, func() {
		closeMenu()
		a.editCustomFile(userMenuFile, sampleMenu)
	})
	list.SetDoneFunc(closeMenu)
	width = min(max(width, 40), 100)
	a.showModal("usermenu", centered(list, width, min(len(entries)+3, 20)), list)
}

// openFile is Enter on a file: archives open like directories, other files
// follow filetypes.toml.
func (a *App) openFile(index int, e vfs.Entry) {
	panel := a.panels[index]
	if _, ok := archive.Detect(e.Name); ok {
		a.openArchive(index, e)
		return
	}
	if panel.FS().ID() != "local" {
		return
	}
	types, err := custom.LoadFileTypes(a.customPath(fileTypesFile))
	if err != nil {
		a.showMessage("error", a.tr.T("error.title"), a.tr.T("custom.loaderror", err.Error()))
		return
	}
	ft, ok := custom.FindType(types, e.Name)
	if !ok || strings.TrimSpace(ft.Open) == "" {
		return
	}
	line := expandMacros(ft.Open, macroContext{
		current: e.Name, selected: []string{e.Name}, dir: panel.Path(),
	})
	a.afterCommand(runInTerminal(a, panel.Path(), []string{"sh", "-c", line}, false))
}

// viewerCommand returns the command of filetypes.toml that replaces the
// internal viewer for a file, with its macros expanded.
func (a *App) viewerCommand(panel *Panel, e vfs.Entry) (string, bool) {
	if panel.FS().ID() != "local" {
		return "", false
	}
	types, err := custom.LoadFileTypes(a.customPath(fileTypesFile))
	if err != nil {
		return "", false
	}
	ft, ok := custom.FindType(types, e.Name)
	if !ok || strings.TrimSpace(ft.View) == "" {
		return "", false
	}
	return expandMacros(ft.View, macroContext{current: e.Name, selected: []string{e.Name}, dir: panel.Path()}), true
}

// themeSample is the sample for theme.toml.
func themeSample() string {
	var b strings.Builder
	b.WriteString("# Colours that replace those of the chosen theme (F12). Remove the # of a line to use it.\n")
	b.WriteString("# A colour is a name (black, white, silver, gray, navy, teal, aqua, green, yellow, red, maroon, ...)\n")
	b.WriteString("# or #rrggbb. Changes apply at the next start.\n\n")
	for _, k := range ThemeKeys() {
		fmt.Fprintf(&b, "# %s = \"\"\n", k)
	}
	return b.String()
}
