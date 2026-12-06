package main

import (
	"os"

	"github.com/gdamore/tcell/v2/terminfo"
)

// keepKeypadNumeric stops the program from switching the terminal's numeric
// keypad to "application mode". In that mode terminals such as PuTTY send
// escape sequences instead of digits, so the keypad could not be used to type
// numbers (ports, for example). The program has no use for those sequences.
func keepKeypadNumeric() {
	ti, err := terminfo.LookupTerminfo(os.Getenv("TERM"))
	if err != nil {
		return // unknown terminal: tcell reports the problem itself
	}
	plain := *ti
	plain.EnterKeypad = ""
	plain.ExitKeypad = ""
	terminfo.AddTerminfo(&plain)
}
