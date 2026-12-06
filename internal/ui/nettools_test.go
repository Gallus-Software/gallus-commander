package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
	"guisan/internal/nettools"
)

func TestPingDialogShowsTheResult(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.a.app.QueueUpdate(func() { ta.a.askNetTool(toolPing) })
	ta.waitFor("the dialog", func() bool { return ta.hasModal("nettool") })
	ta.key(tcell.KeyCtrlA) // start of line; the field holds the suggested host
	for i := 0; i < 40; i++ {
		ta.key(tcell.KeyDelete)
	}
	ta.typeText("127.0.0.1")
	ta.key(tcell.KeyEnter)
	ta.waitFor("the output window", func() bool { return ta.hasModal("nettoolout") })
	ta.waitFor("the statistics", func() bool { _, _, ok := findAbove(ta, "answered"); return ok })
	ta.key(tcell.KeyEscape)
	if ta.hasModal("nettoolout") {
		t.Error("Esc must close the window")
	}
}

func TestPingDialogNeedsAHost(t *testing.T) {
	ta := startTestApp(t, config.Default())
	ta.a.app.QueueUpdate(func() { ta.a.lastNetHost = ""; ta.a.askNetTool(toolTrace) })
	ta.waitFor("the dialog", func() bool { return ta.hasModal("nettool") })
	ta.key(tcell.KeyCtrlA)
	for i := 0; i < 40; i++ {
		ta.key(tcell.KeyDelete)
	}
	ta.key(tcell.KeyEnter)
	ta.waitFor("the message", func() bool { return ta.hasModal("error") })
}

func TestFormatHop(t *testing.T) {
	h := nettools.Hop{TTL: 3, Addr: "10.0.0.1", Name: "gw.lan", RTTs: []time.Duration{1500 * time.Microsecond, 0}}
	got := formatHop(h, "no reply")
	if !strings.Contains(got, "gw.lan (10.0.0.1)") || !strings.Contains(got, "1.5 ms") || !strings.HasSuffix(got, "*") {
		t.Errorf("formatHop = %q", got)
	}
	if got := formatHop(nettools.Hop{TTL: 4}, "no reply"); !strings.HasSuffix(got, "no reply") {
		t.Errorf("silent hop = %q", got)
	}
}
