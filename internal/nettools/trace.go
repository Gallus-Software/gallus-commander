package nettools

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// ErrTraceUnavailable is returned when neither a raw ICMP socket (root) nor a
// traceroute program is available.
var ErrTraceUnavailable = errors.New("traceroute needs root rights or an installed traceroute or tracepath program")

// TraceOptions control Trace.
type TraceOptions struct {
	MaxHops int           // 0 means 30
	Probes  int           // probes per hop; 0 means 3
	Timeout time.Duration // wait per probe; 0 means two seconds
}

// Hop is one line of a traceroute.
type Hop struct {
	TTL  int
	Addr string          // empty when nothing answered
	Name string          // reverse name, may be empty
	RTTs []time.Duration // one per answered probe, 0 for a lost one
	Last bool            // the destination answered
}

// Trace follows the route to host and calls each for every hop. It reports
// the method used ("icmp" or the name of the external program).
func Trace(ctx context.Context, host string, opt TraceOptions, each func(Hop), line func(string)) (string, error) {
	if opt.MaxHops <= 0 {
		opt.MaxHops = 30
	}
	if opt.Probes <= 0 {
		opt.Probes = 3
	}
	if opt.Timeout <= 0 {
		opt.Timeout = 2 * time.Second
	}
	ip, err := resolve(ctx, host)
	if err != nil {
		return "", err
	}
	if ip4 := ip.To4(); ip4 != nil {
		if conn, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0"); err == nil {
			defer conn.Close()
			return "icmp", traceICMP(ctx, conn, ip4, opt, each)
		}
	}
	return externalTrace(ctx, ip, opt, line)
}

func traceICMP(ctx context.Context, conn *icmp.PacketConn, dst net.IP, opt TraceOptions, each func(Hop)) error {
	pc := conn.IPv4PacketConn()
	id := os.Getpid() & 0xffff
	seq := 0
	buf := make([]byte, 1500)
	for ttl := 1; ttl <= opt.MaxHops; ttl++ {
		if err := pc.SetTTL(ttl); err != nil {
			return fmt.Errorf("set TTL: %w", err)
		}
		hop := Hop{TTL: ttl}
		for p := 0; p < opt.Probes; p++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			seq++
			msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{ID: id, Seq: seq, Data: []byte("gallus-commander")}}
			data, err := msg.Marshal(nil)
			if err != nil {
				return fmt.Errorf("build echo request: %w", err)
			}
			start := time.Now()
			if _, err := conn.WriteTo(data, &net.IPAddr{IP: dst}); err != nil {
				return fmt.Errorf("send: %w", err)
			}
			deadline := start.Add(opt.Timeout)
			var rtt time.Duration
		wait:
			for {
				if err := ctx.Err(); err != nil {
					return err
				}
				_ = conn.SetReadDeadline(minTime(deadline, time.Now().Add(200*time.Millisecond)))
				n, peer, err := conn.ReadFrom(buf)
				if err != nil {
					var ne net.Error
					if errors.As(err, &ne) && ne.Timeout() {
						if time.Now().After(deadline) {
							break wait
						}
						continue
					}
					return fmt.Errorf("receive: %w", err)
				}
				m, err := icmp.ParseMessage(1, buf[:n])
				if err != nil {
					continue
				}
				switch body := m.Body.(type) {
				case *icmp.Echo:
					if m.Type == ipv4.ICMPTypeEchoReply && body.ID == id && body.Seq == seq {
						hop.Last = true
						rtt = time.Since(start)
						hop.Addr = peer.String()
						break wait
					}
				case *icmp.TimeExceeded:
					if matchesProbe(body.Data, id, seq) {
						rtt = time.Since(start)
						hop.Addr = peer.String()
						break wait
					}
				case *icmp.DstUnreach:
					if matchesProbe(body.Data, id, seq) {
						hop.Last = true
						rtt = time.Since(start)
						hop.Addr = peer.String()
						break wait
					}
				}
			}
			hop.RTTs = append(hop.RTTs, rtt)
		}
		if hop.Addr != "" {
			if names, err := net.DefaultResolver.LookupAddr(ctx, hop.Addr); err == nil && len(names) > 0 {
				hop.Name = strings.TrimSuffix(names[0], ".")
			}
		}
		each(hop)
		if hop.Last {
			return nil
		}
	}
	return nil
}

// matchesProbe checks the copy of our request inside an ICMP error: the IP
// header followed by the first eight bytes of the echo request.
func matchesProbe(data []byte, id, seq int) bool {
	if len(data) < 20 {
		return false
	}
	ihl := int(data[0]&0x0f) * 4
	if len(data) < ihl+8 || data[9] != 1 {
		return false
	}
	icmpPart := data[ihl:]
	gotID := int(icmpPart[4])<<8 | int(icmpPart[5])
	gotSeq := int(icmpPart[6])<<8 | int(icmpPart[7])
	return icmpPart[0] == byte(ipv4.ICMPTypeEcho) && gotID == id && gotSeq == seq
}

// externalTrace runs traceroute or tracepath and passes its lines on.
func externalTrace(ctx context.Context, ip net.IP, opt TraceOptions, line func(string)) (string, error) {
	for _, tool := range []struct {
		name string
		args []string
	}{
		{"traceroute", []string{"-n", "-m", fmt.Sprint(opt.MaxHops), ip.String()}},
		{"tracepath", []string{"-n", "-m", fmt.Sprint(opt.MaxHops), ip.String()}},
	} {
		path, err := exec.LookPath(tool.name)
		if err != nil {
			continue
		}
		cmd := exec.CommandContext(ctx, path, tool.args...)
		out, err := cmd.StdoutPipe()
		if err != nil {
			return tool.name, fmt.Errorf("run %s: %w", tool.name, err)
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return tool.name, fmt.Errorf("run %s: %w", tool.name, err)
		}
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			line(sc.Text())
		}
		err = cmd.Wait()
		if ctx.Err() != nil {
			return tool.name, ctx.Err()
		}
		if err != nil {
			return tool.name, fmt.Errorf("%s: %w", tool.name, err)
		}
		return tool.name, nil
	}
	return "", ErrTraceUnavailable
}
