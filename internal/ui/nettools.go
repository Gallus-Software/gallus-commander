package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"guisan/internal/nettools"
)

// The network tools of the Tools menu.
const (
	toolLookup = "lookup"
	toolPing   = "ping"
	toolTrace  = "trace"
)

func ms(d time.Duration) string { return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond)) }

// defaultHost is what the tool dialogs suggest: the last host used, else the
// host of the connection shown in the active panel.
func (a *App) defaultHost() string {
	if a.lastNetHost != "" {
		return a.lastNetHost
	}
	label := labelOf(a.panels[a.active].FS())
	if i := strings.LastIndex(label, "@"); i >= 0 {
		label = label[i+1:]
	}
	if i := strings.Index(label, "/"); i >= 0 {
		label = label[:i]
	}
	return label
}

// askNetTool asks for the target of a network tool and runs it.
func (a *App) askNetTool(kind string) {
	t := a.tr.T
	const width = 64
	form := tview.NewForm()
	form.SetItemPadding(0)
	fieldWidth := width - 36
	form.AddInputField(t("nettool.host"), a.defaultHost(), fieldWidth, nil, nil)
	switch kind {
	case toolLookup:
		types := append([]string{t("nettool.type.default")}, nettools.Types...)
		form.AddDropDown(t("nettool.type"), types, 0, nil)
		form.AddInputField(t("nettool.server"), "", fieldWidth, nil, nil)
	case toolPing:
		form.AddInputField(t("nettool.count"), "4", 6, func(_ string, r rune) bool { return r >= '0' && r <= '9' }, nil)
	}
	title := t("nettool." + kind + ".title")
	closeForm := func() { a.closeModal("nettool") }
	start := func() {
		host := strings.TrimSpace(form.GetFormItem(0).(*tview.InputField).GetText())
		if host == "" {
			a.showMessage("error", t("error.title"), t("nettool.nohost"))
			return
		}
		a.lastNetHost = host
		switch kind {
		case toolLookup:
			i, _ := form.GetFormItem(1).(*tview.DropDown).GetCurrentOption()
			q := nettools.Query{Name: host, Server: form.GetFormItem(2).(*tview.InputField).GetText()}
			if i > 0 {
				q.Type = nettools.Types[i-1]
			}
			closeForm()
			a.runLookup(q)
		case toolPing:
			count, _ := strconv.Atoi(form.GetFormItem(1).(*tview.InputField).GetText())
			closeForm()
			a.runPing(host, count)
		default:
			closeForm()
			a.runTrace(host)
		}
	}
	form.AddButton(t("nettool.start"), start)
	form.AddButton(t("button.cancel"), closeForm)
	form.SetCancelFunc(closeForm)
	form.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		if ev.Key() == tcell.KeyEnter {
			if item, _ := form.GetFocusedItemIndex(); item == 0 {
				start()
				return nil
			}
		}
		return ev
	})
	form.SetBorder(true).SetTitle(" " + title + " ")
	a.showModal("nettool", centered(form, width, form.GetFormItemCount()+6), form)
}

// toolOutput is the window that shows what a network tool prints.
type toolOutput struct {
	a    *App
	view *tview.TextView
	ctx  context.Context
	done bool
	// closed is set on the UI goroutine when the window is gone.
	closed bool
}

// line adds a line from any goroutine.
func (o *toolOutput) line(text string) {
	o.a.app.QueueUpdateDraw(func() {
		if !o.closed {
			fmt.Fprintln(o.view, tview.Escape(text))
			o.view.ScrollToEnd()
		}
	})
}

// showToolOutput opens the output window and runs work in the background.
// Esc closes the window and stops the work.
func (a *App) showToolOutput(title string, work func(ctx context.Context, out *toolOutput) error) {
	ctx, cancel := context.WithCancel(context.Background())
	o := &toolOutput{a: a, ctx: ctx}
	o.view = tview.NewTextView().SetDynamicColors(true).SetScrollable(true)
	o.view.SetBorder(true).SetTitle(" " + title + " ")
	hint := tview.NewTextView().SetTextAlign(tview.AlignCenter).SetText(a.tr.T("nettool.hint"))
	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(o.view, 0, 1, true).
		AddItem(hint, 1, 0, false)
	closeOut := func() {
		o.closed = true
		cancel()
		a.closeModal("nettoolout")
	}
	o.view.SetInputCapture(func(ev *tcell.EventKey) *tcell.EventKey {
		switch ev.Key() {
		case tcell.KeyEscape, tcell.KeyEnter, tcell.KeyF10:
			closeOut()
			return nil
		}
		return ev
	})
	a.showModal("nettoolout", centered(box, 76, 22), o.view)
	a.modals[len(a.modals)-1].bounds = box
	go func() {
		err := work(ctx, o)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			o.line(a.tr.T("nettool.error", err.Error()))
		}
		a.app.QueueUpdateDraw(func() { o.done = true })
	}()
}

func (a *App) runLookup(q nettools.Query) {
	t := a.tr.T
	a.showToolOutput(t("nettool.lookup.title")+": "+q.Name, func(ctx context.Context, o *toolOutput) error {
		if q.Server != "" {
			o.line(t("nettool.lookup.server", q.Server))
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		lines, err := nettools.Lookup(cctx, q)
		for _, l := range lines {
			o.line(l)
		}
		return err
	})
}

func (a *App) runPing(host string, count int) {
	t := a.tr.T
	a.showToolOutput(t("nettool.ping.title")+": "+host, func(ctx context.Context, o *toolOutput) error {
		noted := false
		stats, err := nettools.Ping(ctx, host, nettools.PingOptions{Count: count}, func(r nettools.PingReply) {
			if r.Err != nil {
				o.line(t("nettool.ping.timeout", r.Seq, r.Addr))
				return
			}
			o.line(t("nettool.ping.reply", r.Seq, r.Addr, ms(r.RTT)))
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		if stats.Method == nettools.MethodTCP && !noted {
			o.line(t("nettool.ping.tcpnote"))
		}
		if stats.Sent > 0 {
			lost := 100 - 100*stats.Received/stats.Sent
			o.line("")
			o.line(t("nettool.ping.stats", stats.Sent, stats.Received, lost, ms(stats.Min), ms(stats.Avg), ms(stats.Max)))
		}
		return nil
	})
}

func (a *App) runTrace(host string) {
	t := a.tr.T
	a.showToolOutput(t("nettool.trace.title")+": "+host, func(ctx context.Context, o *toolOutput) error {
		_, err := nettools.Trace(ctx, host, nettools.TraceOptions{}, func(h nettools.Hop) {
			o.line(formatHop(h, t("nettool.trace.silent")))
		}, o.line)
		if errors.Is(err, nettools.ErrTraceUnavailable) {
			return errors.New(t("nettool.trace.unavailable"))
		}
		return err
	})
}

// formatHop renders one traceroute line: the hop, the address and the times.
func formatHop(h nettools.Hop, silent string) string {
	if h.Addr == "" {
		return fmt.Sprintf("%2d  %s", h.TTL, silent)
	}
	who := h.Addr
	if h.Name != "" && h.Name != h.Addr {
		who = h.Name + " (" + h.Addr + ")"
	}
	var times []string
	for _, r := range h.RTTs {
		if r == 0 {
			times = append(times, "*")
		} else {
			times = append(times, ms(r))
		}
	}
	return fmt.Sprintf("%2d  %s  %s", h.TTL, who, strings.Join(times, "  "))
}
