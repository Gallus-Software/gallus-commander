package nettools

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// The TCP fallback measures a connection; a closed port still proves that the
// host is up.
func TestPingTCPFallbackAndCancel(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := l.Addr().(*net.TCPAddr).Port
	opt := PingOptions{Count: 2, Interval: 10 * time.Millisecond, Timeout: time.Second, TCPPorts: []int{port}}
	ip := net.ParseIP("127.0.0.1")
	probe := tcpProber(context.Background(), ip, opt)
	if r := probe(1); r.Err != nil || r.Addr != "127.0.0.1" {
		t.Errorf("open port: %+v", r)
	}
	l.Close()
	if r := probe(2); r.Err != nil {
		t.Errorf("a refused connection must count as an answer on Linux: %+v", r)
	}
}

func TestPingLoopbackWhateverMethod(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var got []PingReply
	stats, err := Ping(ctx, "127.0.0.1", PingOptions{Count: 2, Interval: 20 * time.Millisecond, Timeout: time.Second, TCPPorts: []int{1}}, func(r PingReply) { got = append(got, r) })
	if err != nil {
		t.Fatal(err)
	}
	if stats.Sent != 2 || len(got) != 2 {
		t.Fatalf("stats = %+v, replies = %v", stats, got)
	}
	if stats.Method != MethodTCP && stats.Received != 2 {
		t.Errorf("an ICMP ping of the loopback was not answered: %+v %v", stats, got)
	}
	t.Logf("method %s, %d of %d answered", stats.Method, stats.Received, stats.Sent)
}

func TestPingStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stats, err := Ping(ctx, "127.0.0.1", PingOptions{Count: 5}, func(PingReply) {})
	if !errors.Is(err, context.Canceled) || stats.Sent != 0 {
		t.Errorf("stats = %+v, err = %v", stats, err)
	}
}

func TestTraceLoopback(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var hops []Hop
	method, err := Trace(ctx, "127.0.0.1", TraceOptions{MaxHops: 3, Probes: 1, Timeout: time.Second}, func(h Hop) { hops = append(hops, h) }, func(string) {})
	if errors.Is(err, ErrTraceUnavailable) {
		t.Skip("no raw socket and no traceroute program")
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("method %s, hops %+v", method, hops)
	if method == "icmp" && (len(hops) != 1 || !hops[0].Last || hops[0].Addr != "127.0.0.1") {
		t.Errorf("hops = %+v", hops)
	}
}

func TestMatchesProbe(t *testing.T) {
	// A 20 byte IP header (protocol 1) followed by an echo request with id 0x1234, seq 7.
	data := make([]byte, 28)
	data[0], data[9] = 0x45, 1
	data[20], data[24], data[25], data[26], data[27] = 8, 0x12, 0x34, 0, 7
	if !matchesProbe(data, 0x1234, 7) || matchesProbe(data, 0x1234, 8) || matchesProbe(data[:10], 0x1234, 7) {
		t.Error("matchesProbe is wrong")
	}
}
