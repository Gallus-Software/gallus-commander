package nettools

import (
	"errors"
	"syscall"
)

var errConnRefused = syscall.ECONNREFUSED

// wsaConnRefused is WSAECONNREFUSED, the refusal as Windows reports it.
const wsaConnRefused = 10061

// isRefused reports whether err means the host answered with a refusal.
func isRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == wsaConnRefused
}
