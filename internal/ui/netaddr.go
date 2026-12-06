package ui

import (
	"net"
	"sort"
	"strings"
)

// lanAddr is one IPv4 address of this computer, with the interface it is on.
type lanAddr struct {
	Iface string
	IP    string
}

// ifaceInfo is what filterAddrs needs to know about a network interface.
type ifaceInfo struct {
	Name     string
	Up       bool
	Loopback bool
	IPs      []net.IP
}

// virtualPrefixes are interface names of containers and virtual machines;
// their addresses are not the ones a person looks for.
var virtualPrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "cali", "lxc", "lxd", "podman", "vmnet", "vboxnet", "tun", "tap"}

// filterAddrs picks the IPv4 addresses worth showing: interfaces that are up,
// no loopback, no link-local (169.254.x.x), no container or VM bridges. Private
// (LAN) addresses come first, then the rest, each group ordered by interface
// name and address.
func filterAddrs(ifaces []ifaceInfo) []lanAddr {
	type entry struct {
		lanAddr
		private bool
	}
	var found []entry
	for _, ifc := range ifaces {
		if !ifc.Up || ifc.Loopback || hasAnyPrefix(strings.ToLower(ifc.Name), virtualPrefixes) {
			continue
		}
		for _, ip := range ifc.IPs {
			ip4 := ip.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || ip4.IsMulticast() || ip4.IsUnspecified() {
				continue
			}
			found = append(found, entry{lanAddr{ifc.Name, ip4.String()}, ip4.IsPrivate()})
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.private != b.private {
			return a.private
		}
		if a.Iface != b.Iface {
			return a.Iface < b.Iface
		}
		return a.IP < b.IP
	})
	out := make([]lanAddr, len(found))
	for i, e := range found {
		out[i] = e.lanAddr
	}
	return out
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// systemAddrs lists the addresses of this computer. A failure to read the
// interfaces gives an empty list; the menu entry then simply does not appear.
func systemAddrs() []lanAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	infos := make([]ifaceInfo, 0, len(ifaces))
	for _, ifc := range ifaces {
		info := ifaceInfo{Name: ifc.Name, Up: ifc.Flags&net.FlagUp != 0, Loopback: ifc.Flags&net.FlagLoopback != 0}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				info.IPs = append(info.IPs, n.IP)
			}
		}
		infos = append(infos, info)
	}
	return filterAddrs(infos)
}
