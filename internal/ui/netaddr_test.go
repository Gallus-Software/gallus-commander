package ui

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"guisan/internal/config"
)

func ips(list ...string) []net.IP {
	out := make([]net.IP, len(list))
	for i, s := range list {
		out[i] = net.ParseIP(s)
	}
	return out
}

func TestFilterAddrs(t *testing.T) {
	got := filterAddrs([]ifaceInfo{
		{Name: "lo", Up: true, Loopback: true, IPs: ips("127.0.0.1")},
		{Name: "eth1", Up: true, IPs: ips("10.0.0.7", "fe80::1", "169.254.3.4")},
		{Name: "eth0", Up: true, IPs: ips("192.168.220.15", "2001:db8::5")},
		{Name: "docker0", Up: true, IPs: ips("172.17.0.1")},
		{Name: "br-1a2b3c", Up: true, IPs: ips("172.18.0.1")},
		{Name: "veth123", Up: true, IPs: ips("172.19.0.2")},
		{Name: "wlan0", Up: false, IPs: ips("192.168.1.9")},
		{Name: "ppp0", Up: true, IPs: ips("203.0.113.8")},
	})
	var texts []string
	for _, a := range got {
		texts = append(texts, a.Iface+" "+a.IP)
	}
	// LAN addresses first (by interface name), then the public one; no
	// loopback, link-local, IPv6, bridges or interfaces that are down.
	want := "eth0 192.168.220.15,eth1 10.0.0.7,ppp0 203.0.113.8"
	if strings.Join(texts, ",") != want {
		t.Errorf("addresses = %v, want %s", texts, want)
	}
}

func TestFilterAddrsEmpty(t *testing.T) {
	if got := filterAddrs(nil); len(got) != 0 {
		t.Errorf("got %v, want none", got)
	}
}

func startWithAddrs(t *testing.T, addrs ...lanAddr) *testApp {
	t.Helper()
	return startTestAppOpts(t, config.Default(), func(o *Options) {
		o.addrs = func() []lanAddr { return addrs }
	})
}

func TestSingleAddressIsShownBetweenHelpAndAbout(t *testing.T) {
	ta := startWithAddrs(t, lanAddr{"eth0", "192.168.220.15"})
	time.Sleep(100 * time.Millisecond)
	row := rowText(ta.screen, 0)
	help, ip, about := strings.Index(row, "Help"), strings.Index(row, "192.168.220.15"), strings.Index(row, "About")
	if help < 0 || ip < help || about < ip {
		t.Fatalf("order wrong: Help %d, IP %d, About %d in %q", help, ip, about, row)
	}
	if strings.Contains(row, "▼") {
		t.Errorf("a single address needs no drop-down marker: %q", row)
	}
	// Right next to Help, not at the right edge.
	if ip > help+4+3 {
		t.Errorf("the address is not next to Help: %q", row)
	}
}

func TestSeveralAddressesDropDownLikeMenus(t *testing.T) {
	ta := startWithAddrs(t, lanAddr{"eth0", "192.168.220.15"}, lanAddr{"eth1", "10.0.0.7"})
	time.Sleep(100 * time.Millisecond)
	row := rowText(ta.screen, 0)
	if !strings.Contains(row, "192.168.220.15 ▼") {
		t.Fatalf("the first address with a marker is missing: %q", row)
	}
	x, y, _ := findTextOnRow(ta.screen, "192.168.220.15", 0)
	ta.click(x+1, y)
	if !ta.hasModal(menuModal) {
		t.Fatalf("modals = %v, want the address menu", ta.modalNames())
	}
	time.Sleep(50 * time.Millisecond)
	// Rows below the bar: the drop-down.
	_, h := ta.screen.Size()
	var below strings.Builder
	for y := 1; y < h-1; y++ {
		below.WriteString(rowText(ta.screen, y))
	}
	for _, want := range []string{"192.168.220.15  eth0", "10.0.0.7", "eth1"} {
		if !strings.Contains(below.String(), want) {
			t.Errorf("%q missing in the drop-down:\n%s", want, dumpScreen(ta.screen))
		}
	}
	ta.key(tcell.KeyEnter) // choosing an address just closes the menu
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v, want none", ta.modalNames())
	}
}

func TestNoAddressNoEntry(t *testing.T) {
	ta := startWithAddrs(t)
	row := rowText(ta.screen, 0)
	if strings.Contains(row, "▼") || strings.Contains(row, "192.") {
		t.Errorf("unexpected address entry: %q", row)
	}
}

func TestAddressMenuHasNoAltShortcutAndKeepsOthersWorking(t *testing.T) {
	ta := startWithAddrs(t, lanAddr{"eth0", "192.168.220.15"})
	// The address starts with "1": Alt+1 must not open anything.
	ta.screen.InjectKey(tcell.KeyRune, '1', tcell.ModAlt)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
	if len(ta.modalNames()) != 0 {
		t.Errorf("modals = %v; the address entry has no shortcut", ta.modalNames())
	}
	// Alt+A still opens About, which now is the eighth entry.
	ta.screen.InjectKey(tcell.KeyRune, 'a', tcell.ModAlt)
	time.Sleep(50 * time.Millisecond)
	ta.sync()
	if !ta.hasModal(menuModal) || ta.a.menuOpen != 7 {
		t.Errorf("modals = %v, menuOpen = %d, want About (7)", ta.modalNames(), ta.a.menuOpen)
	}
	// Left and Right pass through the address entry.
	ta.key(tcell.KeyLeft)
	if ta.a.menuOpen != 6 {
		t.Errorf("menuOpen = %d, want the address entry (6)", ta.a.menuOpen)
	}
}

func TestAddressChangeRedrawsTheBar(t *testing.T) {
	current := []lanAddr{{"eth0", "192.168.220.15"}}
	ta := startTestAppOpts(t, config.Default(), func(o *Options) {
		o.addrs = func() []lanAddr { return current }
	})
	done := make(chan struct{})
	ta.a.app.QueueUpdateDraw(func() {
		current = []lanAddr{{"eth0", "192.168.50.2"}}
		ta.a.refreshAddrs()
		close(done)
	})
	<-done
	time.Sleep(100 * time.Millisecond)
	if row := rowText(ta.screen, 0); !strings.Contains(row, "192.168.50.2") || strings.Contains(row, "192.168.220.15") {
		t.Errorf("bar not updated: %q", row)
	}
}
