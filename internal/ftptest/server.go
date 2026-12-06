// Package ftptest runs an FTP or FTPS server inside the test process, serving
// a temporary directory. It is for tests only.
package ftptest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	ftpserver "github.com/fclairamb/ftpserverlib"
	"github.com/spf13/afero"
)

// Login of the test server.
const (
	User     = "tester"
	Password = "secret"
)

// Mode selects how the server encrypts.
type Mode int

// The server modes.
const (
	Plain    Mode = iota // no TLS offered
	Explicit             // AUTH TLS required
	Implicit             // TLS from the first byte
)

// Server is a running test server.
type Server struct {
	Host string
	Port int
	// Dir is the directory the server serves; tests can fill it directly.
	Dir string
	// Cert is the self-signed certificate of an encrypting server.
	Cert *x509.Certificate
	// Pool trusts Cert, to test the verified path.
	Pool *x509.CertPool

	srv *ftpserver.FtpServer
}

type driver struct {
	s        *Server
	fs       afero.Fs
	mode     Mode
	listener net.Listener
	tlsCfg   *tls.Config
}

func (d *driver) GetSettings() (*ftpserver.Settings, error) {
	s := &ftpserver.Settings{
		Listener:   d.listener,
		PublicHost: "127.0.0.1",
	}
	switch d.mode {
	case Explicit:
		s.TLSRequired = ftpserver.MandatoryEncryption
	case Implicit:
		s.TLSRequired = ftpserver.ImplicitEncryption
	}
	return s, nil
}

func (d *driver) ClientConnected(ftpserver.ClientContext) (string, error) { return "test server", nil }
func (d *driver) ClientDisconnected(ftpserver.ClientContext)              {}

func (d *driver) AuthUser(_ ftpserver.ClientContext, user, pass string) (ftpserver.ClientDriver, error) {
	if user != User || pass != Password {
		return nil, errBadLogin
	}
	return d.fs, nil
}

func (d *driver) GetTLSConfig() (*tls.Config, error) {
	if d.tlsCfg == nil {
		return nil, errNoTLS
	}
	return d.tlsCfg, nil
}

type simpleError string

func (e simpleError) Error() string { return string(e) }

const (
	errBadLogin = simpleError("bad login")
	errNoTLS    = simpleError("this server does not offer TLS")
)

// Start runs a server on a free local port and stops it when the test ends.
func Start(t *testing.T, mode Mode) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	dir := t.TempDir()
	s := &Server{
		Host: "127.0.0.1",
		Port: ln.Addr().(*net.TCPAddr).Port,
		Dir:  dir,
	}
	d := &driver{s: s, fs: afero.NewBasePathFs(afero.NewOsFs(), dir), mode: mode, listener: ln}
	if mode != Plain {
		cert, parsed := selfSigned(t)
		s.Cert = parsed
		s.Pool = x509.NewCertPool()
		s.Pool.AddCert(parsed)
		d.tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		if mode == Implicit {
			// The server library only wraps listeners it creates itself.
			d.listener = tls.NewListener(ln, d.tlsCfg)
		}
	}
	s.srv = ftpserver.NewFtpServer(d)
	if err := s.srv.Listen(); err != nil {
		t.Fatalf("start FTP server: %v", err)
	}
	go func() { _ = s.srv.Serve() }()
	t.Cleanup(func() { _ = s.srv.Stop() })
	return s
}

// selfSigned creates a certificate for 127.0.0.1 that no system root signed.
func selfSigned(t *testing.T) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "guisan test server"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, parsed
}
