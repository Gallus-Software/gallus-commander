package nettools

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// fakeDNS answers A and MX questions for example.test over UDP.
func fakeDNS(t *testing.T) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			var req dnsmessage.Message
			if req.Unpack(buf[:n]) != nil || len(req.Questions) == 0 {
				continue
			}
			q := req.Questions[0]
			resp := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: req.ID, Response: true, Authoritative: true, RecursionAvailable: true},
				Questions: req.Questions,
			}
			switch q.Type {
			case dnsmessage.TypeA:
				resp.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: [4]byte{192, 0, 2, 7}},
				}}
			case dnsmessage.TypeMX:
				resp.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: dnsmessage.TypeMX, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.MXResource{Pref: 10, MX: dnsmessage.MustNewName("mail.example.test.")},
				}}
			}
			out, err := resp.Pack()
			if err == nil {
				_, _ = pc.WriteTo(out, addr)
			}
		}
	}()
	return pc.LocalAddr().String()
}

func TestLookupAsksTheGivenServer(t *testing.T) {
	server := fakeDNS(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	a, err := Lookup(ctx, Query{Name: "example.test", Type: "A", Server: server})
	if err != nil || len(a) != 1 || !strings.Contains(a[0], "192.0.2.7") {
		t.Fatalf("A = %v, %v", a, err)
	}
	mx, err := Lookup(ctx, Query{Name: "example.test", Type: "mx", Server: server})
	if err != nil || len(mx) != 1 || !strings.Contains(mx[0], "10 mail.example.test.") {
		t.Fatalf("MX = %v, %v", mx, err)
	}
	if _, err := Lookup(ctx, Query{Name: "example.test", Type: "BOGUS", Server: server}); err == nil {
		t.Error("an unknown type was accepted")
	}
	if _, err := Lookup(ctx, Query{Name: " "}); err == nil {
		t.Error("an empty name was accepted")
	}
}
