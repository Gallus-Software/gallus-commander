// Package nettools holds the small network tools of the program: DNS lookup,
// ping and traceroute. They use no external programs where the system allows
// it, so the single static binary keeps working on any distribution.
package nettools

import (
	"context"
	"fmt"
	"net"
	"strings"
)

// Query describes a DNS lookup.
type Query struct {
	// Name is a host name, or an IP address for a reverse lookup (PTR).
	Name string
	// Type is A, AAAA, MX, NS, TXT, CNAME, PTR or SRV; empty looks for
	// addresses (A and AAAA). For SRV the name is _service._proto.domain.
	Type string
	// Server is the DNS server to ask, "host" or "host:port"; empty uses the
	// system's resolver.
	Server string
}

// Types lists the record types that Lookup understands, in display order.
var Types = []string{"A", "AAAA", "MX", "NS", "TXT", "CNAME", "PTR", "SRV"}

// resolverFor returns the resolver that asks the given server.
func resolverFor(server string) *net.Resolver {
	server = strings.TrimSpace(server)
	if server == "" {
		return net.DefaultResolver
	}
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(strings.Trim(server, "[]"), "53")
	}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, server)
		},
	}
}

// Lookup asks DNS and returns one line per answer.
func Lookup(ctx context.Context, q Query) ([]string, error) {
	name := strings.TrimSpace(q.Name)
	if name == "" {
		return nil, fmt.Errorf("no name given")
	}
	r := resolverFor(q.Server)
	typ := strings.ToUpper(strings.TrimSpace(q.Type))
	if typ == "" && net.ParseIP(name) != nil {
		typ = "PTR"
	}
	var out []string
	wrap := func(err error) error { return fmt.Errorf("lookup %s %s: %w", typ, name, err) }

	switch typ {
	case "", "A", "AAAA":
		network := map[string]string{"": "ip", "A": "ip4", "AAAA": "ip6"}[typ]
		ips, err := r.LookupIP(ctx, network, name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, ip := range ips {
			kind := "A"
			if ip.To4() == nil {
				kind = "AAAA"
			}
			out = append(out, fmt.Sprintf("%s\t%s\t%s", name, kind, ip))
		}
	case "MX":
		mx, err := r.LookupMX(ctx, name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, m := range mx {
			out = append(out, fmt.Sprintf("%s\tMX\t%d %s", name, m.Pref, m.Host))
		}
	case "NS":
		ns, err := r.LookupNS(ctx, name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, n := range ns {
			out = append(out, fmt.Sprintf("%s\tNS\t%s", name, n.Host))
		}
	case "TXT":
		txt, err := r.LookupTXT(ctx, name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, t := range txt {
			out = append(out, fmt.Sprintf("%s\tTXT\t%q", name, t))
		}
	case "CNAME":
		c, err := r.LookupCNAME(ctx, name)
		if err != nil {
			return nil, wrap(err)
		}
		out = append(out, fmt.Sprintf("%s\tCNAME\t%s", name, c))
	case "PTR":
		names, err := r.LookupAddr(ctx, name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, n := range names {
			out = append(out, fmt.Sprintf("%s\tPTR\t%s", name, n))
		}
	case "SRV":
		_, srvs, err := r.LookupSRV(ctx, "", "", name)
		if err != nil {
			return nil, wrap(err)
		}
		for _, s := range srvs {
			out = append(out, fmt.Sprintf("%s\tSRV\t%d %d %d %s", name, s.Priority, s.Weight, s.Port, s.Target))
		}
	default:
		return nil, fmt.Errorf("unknown record type %q", typ)
	}
	if len(out) == 0 {
		return nil, wrap(fmt.Errorf("no records"))
	}
	return out, nil
}
