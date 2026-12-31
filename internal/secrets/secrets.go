// Package secrets encrypts the values of secret fields with a server key.
//
// Each value has its own random data key, which is encrypted with the first
// key of the key file. Changing the server key replaces only the encrypted data
// keys. Both parts are bound to the record and field that they belong to.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

const (
	version      = 1
	mode         = "server"
	maxKeyFile   = 64 << 10
	nonceSize    = 12
	keySize      = 32
	recipientTag = "entitybase/secrets/recipient/v1\x00"
)

var (
	// ErrKeyUnavailable means that the key file lacks the key of a value.
	ErrKeyUnavailable = errors.New("secret key unavailable")
	// ErrInvalid means that a value was altered or belongs to another field.
	ErrInvalid = errors.New("invalid sealed value")
)

// Keyring holds the server keys. It never prints them.
type Keyring struct {
	keys       [][]byte
	recipients []string
}

func (Keyring) String() string {
	return "Keyring{redacted}"
}

func (Keyring) GoString() string {
	return "secrets.Keyring{redacted}"
}

func (Keyring) LogValue() slog.Value {
	return slog.StringValue("Keyring{redacted}")
}

func (Keyring) MarshalJSON() ([]byte, error) {
	return []byte(`"Keyring{redacted}"`), nil
}

// Binding identifies the field that a value belongs to.
type Binding struct {
	Tenant string
	Entity string
	Record string
	Field  string
}

// Sealed is an encrypted value with its encrypted data key.
type Sealed struct {
	Version    int
	Mode       string
	Ciphertext []byte
	Recipient  string
	WrappedKey []byte
}

// Load reads the key file, with one base64 key of 32 bytes on each line.
func Load(path string) (*Keyring, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	if info.Mode().Perm()&0044 != 0 {
		slog.Warn("secret key file is readable by group or others", "path", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxKeyFile+1))
	if err != nil {
		return nil, fmt.Errorf("read key file: %w", err)
	}
	return Parse(data)
}

func Parse(data []byte) (*Keyring, error) {
	if len(data) > maxKeyFile {
		return nil, fmt.Errorf("key file exceeds %d bytes", maxKeyFile)
	}
	kr := &Keyring{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, err := base64.StdEncoding.DecodeString(line)
		if err != nil {
			return nil, fmt.Errorf("key file line %d: invalid base64", i+1)
		}
		if len(key) != keySize {
			return nil, fmt.Errorf("key file line %d: key must be %d bytes", i+1, keySize)
		}
		for _, existing := range kr.keys {
			if string(existing) == string(key) {
				return nil, fmt.Errorf("key file line %d: duplicate key", i+1)
			}
		}
		kr.keys = append(kr.keys, append([]byte(nil), key...))
		kr.recipients = append(kr.recipients, recipientFor(key))
	}
	if len(kr.keys) == 0 {
		return nil, errors.New("key file contains no keys")
	}
	return kr, nil
}

func GenerateKey() string {
	key := make([]byte, keySize)
	_, _ = rand.Read(key) // It never fails.
	return base64.StdEncoding.EncodeToString(key)
}

func (k *Keyring) PrimaryRecipient() string {
	if k == nil || len(k.recipients) == 0 {
		return ""
	}
	return k.recipients[0]
}

func (k *Keyring) Has(recipient string) bool {
	if k == nil {
		return false
	}
	for _, candidate := range k.recipients {
		if candidate == recipient {
			return true
		}
	}
	return false
}

func (k *Keyring) Seal(b Binding, plaintext []byte) (Sealed, error) {
	if k == nil || len(k.keys) == 0 {
		return Sealed{}, ErrKeyUnavailable
	}
	dataKey := make([]byte, keySize)
	if _, err := rand.Read(dataKey); err != nil {
		return Sealed{}, fmt.Errorf("generate data key: %w", err)
	}
	valueAEAD, err := newAEAD(dataKey)
	if err != nil {
		return Sealed{}, err
	}
	valueNonce := make([]byte, nonceSize)
	if _, err := rand.Read(valueNonce); err != nil {
		return Sealed{}, fmt.Errorf("generate nonce: %w", err)
	}
	ct := valueAEAD.Seal(valueNonce, valueNonce, plaintext, associatedData("value", b, ""))

	recipient := k.recipients[0]
	wrapAEAD, err := newAEAD(k.keys[0])
	if err != nil {
		return Sealed{}, err
	}
	wrapNonce := make([]byte, nonceSize)
	if _, err := rand.Read(wrapNonce); err != nil {
		return Sealed{}, fmt.Errorf("generate nonce: %w", err)
	}
	wk := wrapAEAD.Seal(wrapNonce, wrapNonce, dataKey, associatedData("wrapped-key", b, recipient))
	return Sealed{Version: version, Mode: mode, Ciphertext: ct, Recipient: recipient, WrappedKey: wk}, nil
}

func (k *Keyring) Open(b Binding, s Sealed) ([]byte, error) {
	if s.Version != version || s.Mode != mode {
		return nil, ErrInvalid
	}
	key := k.keyFor(s.Recipient)
	if key == nil {
		return nil, ErrKeyUnavailable
	}
	dataKey, err := openGCM(key, s.WrappedKey, associatedData("wrapped-key", b, s.Recipient))
	if err != nil || len(dataKey) != keySize {
		return nil, ErrInvalid
	}
	plaintext, err := openGCM(dataKey, s.Ciphertext, associatedData("value", b, ""))
	if err != nil {
		return nil, ErrInvalid
	}
	return plaintext, nil
}

// Rewrap encrypts the data key with the primary key. It does not need the value.
func (k *Keyring) Rewrap(b Binding, s Sealed) (Sealed, bool, error) {
	if s.Version != version || s.Mode != mode {
		return Sealed{}, false, ErrInvalid
	}
	oldKey := k.keyFor(s.Recipient)
	if oldKey == nil {
		return Sealed{}, false, ErrKeyUnavailable
	}
	dataKey, err := openGCM(oldKey, s.WrappedKey, associatedData("wrapped-key", b, s.Recipient))
	if err != nil || len(dataKey) != keySize {
		return Sealed{}, false, ErrInvalid
	}
	if s.Recipient == k.PrimaryRecipient() {
		return s, false, nil
	}
	primary := k.PrimaryRecipient()
	aead, err := newAEAD(k.keys[0])
	if err != nil {
		return Sealed{}, false, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return Sealed{}, false, fmt.Errorf("generate nonce: %w", err)
	}
	s.WrappedKey = aead.Seal(nonce, nonce, dataKey, associatedData("wrapped-key", b, primary))
	s.Recipient = primary
	return s, true, nil
}

func (k *Keyring) keyFor(recipient string) []byte {
	if k == nil {
		return nil
	}
	for i, candidate := range k.recipients {
		if candidate == recipient {
			return k.keys[i]
		}
	}
	return nil
}

func recipientFor(key []byte) string {
	h := sha256.New()
	h.Write([]byte(recipientTag))
	h.Write(key)
	return fmt.Sprintf("server:%x", h.Sum(nil)[:8])
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func openGCM(key, sealed, aad []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, ErrInvalid
	}
	if len(sealed) < nonceSize+aead.Overhead() {
		return nil, ErrInvalid
	}
	return aead.Open(nil, sealed[:nonceSize], sealed[nonceSize:], aad)
}

func associatedData(purpose string, b Binding, recipient string) []byte {
	parts := [][]byte{
		[]byte(purpose), []byte("1"), []byte(mode), []byte(b.Tenant),
		[]byte(b.Entity), []byte(b.Record), []byte(b.Field),
	}
	if purpose == "wrapped-key" {
		parts = append(parts, []byte(recipient))
	}
	var out []byte
	for _, part := range parts {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		out = append(out, size[:]...)
		out = append(out, part...)
	}
	return out
}
