package vfs

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ErrHostKeyRejected is returned when the user does not trust an unknown host key.
var ErrHostKeyRejected = errors.New("host key rejected")

// HostKeyChangedError is returned when a known host presents a different key.
// The connection is never made in this case; it may be a man-in-the-middle
// attack.
type HostKeyChangedError struct {
	Host        string
	Fingerprint string // of the key the server presented now
	KnownHosts  string // path of the file holding the old key
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("the host key of %s has changed (now %s); see %s", e.Host, e.Fingerprint, e.KnownHosts)
}

// HostKeyInfo describes an unknown host key for the confirmation question.
type HostKeyInfo struct {
	Host        string
	Type        string // for example ssh-ed25519
	Fingerprint string // SHA256:...
}

// Confirm asks the user whether to trust an unknown host key. It may block.
type Confirm func(HostKeyInfo) bool

// HostKeyCallback verifies server keys against the known_hosts file at path.
// Unknown hosts are passed to confirm and, when trusted, appended to the
// file. Changed keys are always refused.
func HostKeyCallback(path string, confirm Confirm) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := ensureKnownHostsFile(path); err != nil {
			return err
		}
		// Re-read the file on every connection so that entries added by
		// another running instance are seen.
		check, err := knownhosts.New(path)
		if err != nil {
			return fmt.Errorf("read known hosts %q: %w", path, err)
		}
		err = check(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return fmt.Errorf("verify host key of %s: %w", hostname, err)
		}
		fingerprint := ssh.FingerprintSHA256(key)
		if len(keyErr.Want) > 0 {
			return &HostKeyChangedError{Host: hostname, Fingerprint: fingerprint, KnownHosts: path}
		}
		if confirm == nil || !confirm(HostKeyInfo{Host: hostname, Type: key.Type(), Fingerprint: fingerprint}) {
			return ErrHostKeyRejected
		}
		return appendKnownHost(path, hostname, key)
	}
}

func ensureKnownHostsFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create directory for %q: %w", path, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create known hosts %q: %w", path, err)
	}
	return f.Close()
}

func appendKnownHost(path, hostname string, key ssh.PublicKey) error {
	line := knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open known hosts %q: %w", path, err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("write known hosts %q: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close known hosts %q: %w", path, err)
	}
	return nil
}
