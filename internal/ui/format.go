package ui

import (
	"fmt"
	"path"
	"strings"
	"unicode/utf8"
)

// humanSize formats a byte count in a compact form such as "1.5K".
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(n)/float64(div), "KMGTP"[exp])
}

// matchPattern reports whether name matches a shell pattern such as "*.txt".
func matchPattern(pattern, name string) (bool, error) {
	ok, err := path.Match(pattern, name)
	if err != nil {
		return false, fmt.Errorf("match pattern %q: %w", pattern, err)
	}
	return ok, nil
}

// shorten cuts s to at most max runes, keeping the end and marking the cut.
func shorten(s string, max int) string {
	if max < 2 || utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return "…" + string(runes[len(runes)-(max-1):])
}

// progressBar draws a bar of the given width for a fraction between 0 and 1.
func progressBar(fraction float64, width int) string {
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	filled := int(fraction*float64(width) + 0.5)
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}
