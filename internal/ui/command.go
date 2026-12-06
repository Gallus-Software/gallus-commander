package ui

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/vfs"
)

// shellQuote quotes s for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// expandCommand replaces the placeholders of a typed command: %f is the file
// under the cursor, %s the marked files (or the file under the cursor when none
// is marked), %% is a percent sign. File names are quoted for the shell.
func expandCommand(cmd, current string, selected []string) string {
	return expandMacros(cmd, macroContext{current: current, selected: selected})
}

// macroContext holds what the macros of a command stand for.
type macroContext struct {
	current      string   // %f: the file under the cursor
	selected     []string // %s: the marked files
	dir          string   // %d: the directory of the active panel
	otherDir     string   // %D: the directory of the other panel
	otherCurrent string   // %F: the file under the cursor in the other panel
}

// expandMacros replaces %f %s %d %D %F, %b (the name of %f without extension),
// %e (the extension of %f without the dot) and %% in cmd. Names are quoted
// for the shell; a macro without a value gives nothing.
func expandMacros(cmd string, c macroContext) string {
	quoteAll := func(names []string) string {
		out := make([]string, len(names))
		for i, n := range names {
			out[i] = shellQuote(n)
		}
		return strings.Join(out, " ")
	}
	one := func(b *strings.Builder, v string) {
		if v != "" {
			b.WriteString(shellQuote(v))
		}
	}
	var b strings.Builder
	for i := 0; i < len(cmd); i++ {
		if cmd[i] != '%' || i+1 >= len(cmd) {
			b.WriteByte(cmd[i])
			continue
		}
		switch cmd[i+1] {
		case 'f':
			one(&b, c.current)
		case 's':
			b.WriteString(quoteAll(c.selected))
		case 'd':
			one(&b, c.dir)
		case 'D':
			one(&b, c.otherDir)
		case 'F':
			one(&b, c.otherCurrent)
		case 'b':
			one(&b, strings.TrimSuffix(c.current, path.Ext(c.current)))
		case 'e':
			one(&b, strings.TrimPrefix(path.Ext(c.current), "."))
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			continue
		}
		i++
	}
	return b.String()
}

// runInTerminal gives the terminal to a program running in dir and takes it
// back when the program ends. Tests replace it.
var runInTerminal = func(a *App, dir string, argv []string, pause bool) error {
	var runErr error
	a.app.Suspend(func() {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir = dir
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			// A program that ends with an error code is normal for a shell
			// command; only failing to start it is a problem.
			if _, isExit := err.(*exec.ExitError); !isExit {
				runErr = fmt.Errorf("run %s: %w", argv[0], err)
			}
		}
		if pause {
			fmt.Fprint(os.Stdout, "\n"+a.tr.T("cmd.pause"))
			_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
		}
	})
	return runErr
}

// localDirOrMessage returns the directory of the active panel when it is on
// this computer; otherwise the user is told that commands run only here.
func (a *App) localDirOrMessage() (string, bool) {
	panel := a.panels[a.active]
	if panel.FS().ID() != "local" {
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("cmd.remote"))
		return "", false
	}
	if pf, ok := panel.FS().(*vfs.Panelized); ok && panel.Path() == "/" {
		// A list of found files: work in the directory of the current one.
		if e := panel.Current(); e != nil {
			return filepath.Dir(pf.Join("/", e.Name)), true
		}
		a.showMessage("info", a.tr.T("app.title"), a.tr.T("cmd.remote"))
		return "", false
	}
	return panel.Path(), true
}

// afterCommand reads both panels again, as the command may have changed files.
func (a *App) afterCommand(err error) {
	for _, p := range a.panels {
		if rerr := p.Reload(); rerr != nil {
			a.showError(rerr)
			break
		}
	}
	a.updateStatus()
	if err != nil {
		a.showOpError(err)
	}
}

// cmdlineLabel is the prompt of the command line: the directory of the
// active panel, shortened from the left.
func (a *App) cmdlineLabel() string {
	panel := a.panels[a.active]
	if panel.FS().ID() != "local" {
		return "⇄ "
	}
	dir := []rune(panel.Path())
	if len(dir) > 30 {
		dir = append([]rune("…"), dir[len(dir)-29:]...)
	}
	return string(dir) + "$ "
}

// newCmdline builds the command line under the panels. Typing letters in a
// panel is still the quick search; Ctrl+X (or a click) moves into the line.
func (a *App) newCmdline() *tview.InputField {
	in := tview.NewInputField()
	a.styleCmdline(in)
	in.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyEnter:
			if ev.Modifiers()&tcell.ModAlt != 0 {
				a.insertCurrentName()
				return nil
			}
			a.runCmdline()
			return nil
		case tcell.KeyUp:
			a.historyStep(-1)
			return nil
		case tcell.KeyDown:
			a.historyStep(1)
			return nil
		}
		return ev
	})
	return in
}

// focusCmdline (Ctrl+X) moves the keys into the command line.
func (a *App) focusCmdline() {
	if _, ok := a.localDirOrMessage(); !ok {
		return
	}
	a.cmdHistPos = len(a.cmdHistory)
	a.app.SetFocus(a.cmdline)
}

// leaveCmdline returns the keys to the active panel.
func (a *App) leaveCmdline() {
	a.app.SetFocus(a.panels[a.active].table)
}

// cmdlineFocused reports whether the command line has the keys.
func (a *App) cmdlineFocused() bool { return a.app.GetFocus() == a.cmdline }

// insertCurrentName (Alt+Enter) puts the quoted name under the cursor into the line.
func (a *App) insertCurrentName() {
	if e := a.panels[a.active].Current(); e != nil {
		a.cmdline.SetText(a.cmdline.GetText() + shellQuote(e.Name) + " ")
	}
}

// historyStep walks through the earlier commands: dir -1 is older.
func (a *App) historyStep(dir int) {
	pos := a.cmdHistPos + dir
	if pos < 0 || pos > len(a.cmdHistory) {
		return
	}
	a.cmdHistPos = pos
	if pos == len(a.cmdHistory) {
		a.cmdline.SetText("")
		return
	}
	a.cmdline.SetText(a.cmdHistory[pos])
}

// cdTarget returns the directory a plain "cd" command asks for, and whether
// the line is such a command. Lines with shell syntax go to the shell.
func cdTarget(line, home, cur string) (string, bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 || fields[0] != "cd" || len(fields) > 2 || strings.ContainsAny(line, ";&|<>$`*?(){}") {
		return "", false
	}
	if len(fields) == 1 {
		return home, true
	}
	target := strings.Trim(fields[1], `'"`)
	switch {
	case target == "~":
		return home, true
	case strings.HasPrefix(target, "~/"):
		return home + target[1:], true
	case strings.HasPrefix(target, "/"):
		return target, true
	}
	return strings.TrimSuffix(cur, "/") + "/" + target, true
}

// runCmdline runs the line in the directory of the active panel with the
// terminal shown, or changes the directory for a plain "cd".
func (a *App) runCmdline() {
	text := strings.TrimSpace(a.cmdline.GetText())
	if text == "" {
		a.leaveCmdline()
		return
	}
	dir, ok := a.localDirOrMessage()
	if !ok {
		return
	}
	a.cmdline.SetText("")
	a.cmdHistory = append(a.cmdHistory, text)
	if len(a.cmdHistory) > 200 {
		a.cmdHistory = a.cmdHistory[len(a.cmdHistory)-200:]
	}
	a.cmdHistPos = len(a.cmdHistory)
	a.leaveCmdline()

	panel := a.panels[a.active]
	home, _ := a.local.Home()
	if target, isCD := cdTarget(text, home, dir); isCD {
		if err := panel.SetPath(path.Clean(target), ""); err != nil {
			a.showError(err)
		}
		a.updateStatus()
		return
	}
	a.afterCommand(runInTerminal(a, dir, []string{"sh", "-c", expandMacros(text, a.macros())}, true))
}

// macros collects what the macros of a command stand for in the two panels.
func (a *App) macros() macroContext {
	panel, other := a.panels[a.active], a.panels[1-a.active]
	c := macroContext{dir: panel.Path()}
	if e := panel.Current(); e != nil && e.Name != ".." {
		c.current = e.Name
	}
	for _, e := range panel.Selection() {
		c.selected = append(c.selected, e.Name)
	}
	if other.FS().ID() == "local" {
		c.otherDir = other.Path()
		if e := other.Current(); e != nil && e.Name != ".." {
			c.otherCurrent = e.Name
		}
	}
	return c
}

// openShell (Ctrl+O) starts the user's shell in the directory of the active
// panel; leaving it with exit returns to the file manager.
func (a *App) openShell() {
	dir, ok := a.localDirOrMessage()
	if !ok {
		return
	}
	shell := strings.TrimSpace(getenv("SHELL"))
	if shell == "" {
		shell = "sh"
	}
	a.afterCommand(runInTerminal(a, dir, []string{shell}, false))
}

// styleCmdline sets the colours of the command line from the theme.
func (a *App) styleCmdline(in *tview.InputField) {
	in.SetLabelColor(a.theme.BarBG)
	in.SetFieldBackgroundColor(a.theme.StatusBG)
	in.SetFieldTextColor(a.theme.StatusFG)
	in.SetBackgroundColor(a.theme.StatusBG)
}
