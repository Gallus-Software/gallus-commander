package nettools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// Method says how a ping was sent.
type Method string

// The ways to ping, best first.
const (
	// MethodICMPUser uses an unprivileged ICMP socket (Linux, needs the
	// sysctl net.ipv4.ping_group_range to include the user's group).
	MethodICMPUser Method = "icmp"
	// MethodICMPRaw uses a raw ICMP socket (root or CAP_NET_RAW).
	MethodICMPRaw Method = "icmp (raw)"
	// MethodTCP connects to a TCP port when ICMP is not allowed.
	MethodTCP Method = "tcp"
)

// PingOptions control Ping.
type PingOptions struct {
	Count    int           // number of probes; 0 means 4
	Interval time.Duration // pause between probes; 0 means one second
	Timeout  time.Duration // wait per probe; 0 means three seconds
	// TCPPorts are tried by the TCP fallback, in order; empty means 443, 80.
	TCPPorts []int
}

// PingReply is the result of one probe.
type PingReply struct {
	Seq  int
	Addr string
	RTT  time.Duration
	Err  error // nil when the probe was answered
}

// PingStats summarise a run.
type PingStats struct {
	Method         Method
	Sent, Received int
	Min, Avg, Max  time.Duration
}

func (o *PingOptions) defaults() {
	if o.Count <= 0 {
		o.Count = 4
	}
	if o.Interval <= 0 {
		o.Interval = time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Second
	}
	if len(o.TCPPorts) == 0 {
		o.TCPPorts = []int{443, 80}
	}
}

// resolve returns the address to probe; IPv4 is preferred because ICMP is
// only implemented for it.
func resolve(ctx context.Context, host string) (net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return ip, nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", host, err)
	}
	for _, a := range ips {
		if a.IP.To4() != nil {
			return a.IP, nil
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve %q: no address", host)
	}
	return ips[0].IP, nil
}

// Ping sends probes to host and calls each for every one. It ends after
// Count probes or when ctx is cancelled.
func Ping(ctx context.Context, host string, opt PingOptions, each func(PingReply)) (PingStats, error) {
	opt.defaults()
	ip, err := resolve(ctx, host)
	if err != nil {
		return PingStats{}, err
	}
	var probe func(seq int) PingReply
	stats := PingStats{}
	if ip.To4() != nil {
		if conn, method := listenICMP(); conn != nil {
			defer conn.Close()
			stats.Method = method
			probe = icmpProber(ctx, conn, method, ip, opt.Timeout)
		}
	}
	if probe == nil {
		stats.Method = MethodTCP
		probe = tcpProber(ctx, ip, opt)
	}

	var total time.Duration
	for seq := 1; seq <= opt.Count; seq++ {
		if ctx.Err() != nil {
			break
		}
		start := time.Now()
		r := probe(seq)
		if ctx.Err() != nil {
			break
		}
		stats.Sent++
		if r.Err == nil {
			stats.Received++
			total += r.RTT
			if stats.Received == 1 || r.RTT < stats.Min {
				stats.Min = r.RTT
			}
			stats.Max = max(stats.Max, r.RTT)
		}
		each(r)
		if seq < opt.Count {
			wait := opt.Interval - time.Since(start)
			select {
			case <-ctx.Done():
			case <-time.After(max(wait, 0)):
			}
		}
	}
	if stats.Received > 0 {
		stats.Avg = total / time.Duration(stats.Received)
	}
	return stats, ctx.Err()
}

// listenICMP opens an ICMP socket, unprivileged first.
func listenICMP() (*icmp.PacketConn, Method) {
	if c, err := icmp.ListenPacket("udp4", "0.0.0.0"); err == nil {
		return c, MethodICMPUser
	}
	if c, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0"); err == nil {
		return c, MethodICMPRaw
	}
	return nil, ""
}

func icmpProber(ctx context.Context, conn *icmp.PacketConn, method Method, ip net.IP, timeout time.Duration) func(int) PingReply {
	id := os.Getpid() & 0xffff
	var dst net.Addr = &net.IPAddr{IP: ip}
	if method == MethodICMPUser {
		dst = &net.UDPAddr{IP: ip}
	}
	return func(seq int) PingReply {
		reply := PingReply{Seq: seq, Addr: ip.String()}
		msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("gallus-commander")}}
		data, err := msg.Marshal(nil)
		if err != nil {
			reply.Err = fmt.Errorf("build echo request: %w", err)
			return reply
		}
		start := time.Now()
		if _, err := conn.WriteTo(data, dst); err != nil {
			reply.Err = fmt.Errorf("send: %w", err)
			return reply
		}
		buf := make([]byte, 1500)
		deadline := start.Add(timeout)
		for {
			if ctx.Err() != nil {
				reply.Err = ctx.Err()
				return reply
			}
			// Short read slices so that cancelling is noticed quickly.
			_ = conn.SetReadDeadline(minTime(deadline, time.Now().Add(200*time.Millisecond)))
			n, _, err := conn.ReadFrom(buf)
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					if time.Now().After(deadline) {
						reply.Err = errors.New("timeout")
						return reply
					}
					continue
				}
				reply.Err = fmt.Errorf("receive: %w", err)
				return reply
			}
			m, err := icmp.ParseMessage(1, buf[:n])
			if err != nil || m.Type != ipv4.ICMPTypeEchoReply {
				continue
			}
			echo, ok := m.Body.(*icmp.Echo)
			// With an unprivileged socket the kernel sets the id.
			if !ok || echo.Seq != seq || (method == MethodICMPRaw && echo.ID != id) {
				continue
			}
			reply.RTT = time.Since(start)
			return reply
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// tcpProber measures how long a TCP connection takes. A refused connection
// also proves that the host is up, so it counts as an answer.
func tcpProber(ctx context.Context, ip net.IP, opt PingOptions) func(int) PingReply {
	return func(seq int) PingReply {
		reply := PingReply{Seq: seq, Addr: ip.String()}
		var lastErr error
		for _, port := range opt.TCPPorts {
			start := time.Now()
			d := net.Dialer{Timeout: opt.Timeout}
			c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip.String(), fmt.Sprint(port)))
			rtt := time.Since(start)
			if err == nil {
				_ = c.Close()
				reply.RTT = rtt
				return reply
			}
			if errors.Is(err, errConnRefused) || isRefused(err) {
				reply.RTT = rtt
				return reply
			}
			lastErr = err
		}
		reply.Err = errors.New("timeout")
		if lastErr != nil && ctx.Err() != nil {
			reply.Err = ctx.Err()
		}
		return reply
	}
}
