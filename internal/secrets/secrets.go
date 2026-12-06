// Package secrets stores passwords and key passphrases: in the system
// keyring when there is one, otherwise in an encrypted file protected by a
// master password. Secrets never appear in errors.
package secrets

import (
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

// ErrNotFound is returned when no secret is stored under a key.
var ErrNotFound = errors.New("secret not found")

// ErrWrongPassword is returned when the master password does not open the
// encrypted file.
var ErrWrongPassword = errors.New("wrong master password")

// ErrCancelled is returned when the user declines to give the master password.
var ErrCancelled = errors.New("master password not given")

// Store keeps secrets under string keys.
type Store interface {
	// Get returns the secret, or ErrNotFound.
	Get(key string) (string, error)
	// Set stores or replaces a secret.
	Set(key, secret string) error
	// Delete removes a secret; removing a missing one is not an error.
	Delete(key string) error
	// Kind names the backend, "keyring" or "file", for display.
	Kind() string
}

const keyringService = "guisan"

// Keyring stores secrets in the system keyring (Secret Service, Keychain,
// Credential Manager).
type Keyring struct{}

// NewKeyring returns the keyring store. Use Available to find out whether the
// system actually has a keyring, which servers without a desktop do not.
func NewKeyring() *Keyring { return &Keyring{} }

// Available reports whether the keyring can be used.
func (*Keyring) Available() bool {
	_, err := keyring.Get(keyringService, "availability-probe")
	return err == nil || errors.Is(err, keyring.ErrNotFound)
}

// Kind implements Store.
func (*Keyring) Kind() string { return "keyring" }

// Get implements Store.
func (*Keyring) Get(key string) (string, error) {
	secret, err := keyring.Get(keyringService, key)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read from keyring: %w", err)
	}
	return secret, nil
}

// Set implements Store.
func (*Keyring) Set(key, secret string) error {
	if err := keyring.Set(keyringService, key, secret); err != nil {
		return fmt.Errorf("write to keyring: %w", err)
	}
	return nil
}

// Delete implements Store.
func (*Keyring) Delete(key string) error {
	err := keyring.Delete(keyringService, key)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("delete from keyring: %w", err)
	}
	return nil
}

// Open returns the keyring when the system has one and otherwise the
// encrypted file at path, which asks for its master password through ask.
func Open(path string, ask PasswordFunc) Store {
	if k := NewKeyring(); k.Available() {
		return k
	}
	return NewFile(path, ask)
}
