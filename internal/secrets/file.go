package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/argon2"
)

// PasswordFunc asks for the master password. create is true when the file
// does not exist yet and a new password is being chosen.
type PasswordFunc func(create bool) (string, error)

// kdfParams are the argon2id costs; they are stored in the file header so
// that they can be raised later without breaking old files.
type kdfParams struct {
	Time    uint32
	Memory  uint32 // KiB
	Threads uint8
}

var defaultParams = kdfParams{Time: 3, Memory: 64 * 1024, Threads: 4}

const (
	magic      = "GSEC1"
	saltSize   = 16
	headerSize = len(magic) + 4 + 4 + 1 + saltSize
	keySize    = 32
	// maxMemory bounds what a damaged or hostile file may make us allocate.
	maxMemory = 1024 * 1024 // KiB
)

// File is an encrypted file of secrets: argon2id derives the key from the
// master password, AES-256-GCM encrypts the content.
type File struct {
	path   string
	ask    PasswordFunc
	params kdfParams

	mu     sync.Mutex
	loaded bool
	salt   []byte
	key    []byte
	data   map[string]string
}

// NewFile returns a store backed by the encrypted file at path. The file is
// only touched when a secret is read or written.
func NewFile(path string, ask PasswordFunc) *File {
	return &File{path: path, ask: ask, params: defaultParams}
}

// Kind implements Store.
func (*File) Kind() string { return "file" }

// Get implements Store.
func (f *File) Get(key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.loaded && !f.exists() {
		return "", ErrNotFound // nothing stored yet, so no password is needed
	}
	if err := f.load(); err != nil {
		return "", err
	}
	secret, ok := f.data[key]
	if !ok {
		return "", ErrNotFound
	}
	return secret, nil
}

// Set implements Store.
func (f *File) Set(key, secret string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.load(); err != nil {
		return err
	}
	f.data[key] = secret
	return f.save()
}

// Delete implements Store.
func (f *File) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.loaded && !f.exists() {
		return nil
	}
	if err := f.load(); err != nil {
		return err
	}
	if _, ok := f.data[key]; !ok {
		return nil
	}
	delete(f.data, key)
	return f.save()
}

func (f *File) exists() bool {
	_, err := os.Stat(f.path)
	return err == nil
}

// load opens the file, or prepares a new one, asking for the master password.
// A wrong password leaves the store unloaded so that the next call asks again.
func (f *File) load() error {
	if f.loaded {
		return nil
	}
	if f.ask == nil {
		return errors.New("the secret file needs a master password but none can be asked for")
	}
	raw, err := os.ReadFile(f.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return f.create()
	case err != nil:
		return fmt.Errorf("read secret file: %w", err)
	}
	if len(raw) < headerSize+12 || string(raw[:len(magic)]) != magic {
		return errors.New("the secret file is damaged or has an unknown format")
	}
	p := raw[len(magic):]
	params := kdfParams{
		Time:    binary.BigEndian.Uint32(p[0:4]),
		Memory:  binary.BigEndian.Uint32(p[4:8]),
		Threads: p[8],
	}
	salt := append([]byte(nil), p[9:9+saltSize]...)
	if params.Time == 0 || params.Memory == 0 || params.Threads == 0 || params.Memory > maxMemory {
		return errors.New("the secret file has invalid key derivation settings")
	}
	password, err := f.ask(false)
	if err != nil {
		return err
	}
	key := derive(password, salt, params)
	plain, err := decrypt(key, raw[:headerSize], raw[headerSize:])
	if err != nil {
		return ErrWrongPassword
	}
	data := map[string]string{}
	if err := json.Unmarshal(plain, &data); err != nil {
		return fmt.Errorf("read secret file content: %w", err)
	}
	f.params, f.salt, f.key, f.data, f.loaded = params, salt, key, data, true
	return nil
}

func (f *File) create() error {
	password, err := f.ask(true)
	if err != nil {
		return err
	}
	if password == "" {
		return errors.New("the master password must not be empty")
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("create salt: %w", err)
	}
	f.salt, f.key = salt, derive(password, salt, f.params)
	f.data, f.loaded = map[string]string{}, true
	return nil
}

func derive(password string, salt []byte, p kdfParams) []byte {
	return argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, keySize)
}

func (f *File) header() []byte {
	h := make([]byte, 0, headerSize)
	h = append(h, magic...)
	h = binary.BigEndian.AppendUint32(h, f.params.Time)
	h = binary.BigEndian.AppendUint32(h, f.params.Memory)
	h = append(h, f.params.Threads)
	return append(h, f.salt...)
}

func (f *File) save() error {
	plain, err := json.Marshal(f.data)
	if err != nil {
		return fmt.Errorf("encode secrets: %w", err)
	}
	header := f.header()
	sealed, err := encrypt(f.key, header, plain)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return fmt.Errorf("create secret directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(f.path), ".secrets-*")
	if err != nil {
		return fmt.Errorf("write secret file: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, fs.ErrPermission) {
		_ = tmp.Close()
		return fmt.Errorf("set permissions of secret file: %w", err)
	}
	if _, err := tmp.Write(append(header, sealed...)); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write secret file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write secret file: %w", err)
	}
	if err := os.Rename(tmp.Name(), f.path); err != nil {
		return fmt.Errorf("replace secret file: %w", err)
	}
	return nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create cipher mode: %w", err)
	}
	return gcm, nil
}

// encrypt returns nonce+ciphertext; the header is authenticated as well.
func encrypt(key, header, plain []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("create nonce: %w", err)
	}
	return gcm.Seal(nonce, nonce, plain, header), nil
}

func decrypt(key, header, sealed []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("secret file too short")
	}
	nonce, body := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, header)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	return plain, nil
}
