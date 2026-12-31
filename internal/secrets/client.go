package secrets

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
)

const (
	clientVersion          = 2
	clientSuite            = "mlkem768x25519-hkdfsha256-aes256gcm"
	clientHPKESecretPrefix = "EB-HPKE-SECRET-1"
	clientHPKEPublicPrefix = "EB-HPKE-PUBLIC-1"
	clientSignSecretPrefix = "EB-SIGN-SECRET-1"
	clientSignPublicPrefix = "EB-SIGN-PUBLIC-1"
	clientHPKEEncSize      = 1120
	clientWrappedKeySize   = clientHPKEEncSize + 32 + 16
)

var (
	ErrNoIdentityKey   = errors.New("no key for this identity")
	ErrUntrustedSigner = errors.New("untrusted signer")
	ErrInvalidClient   = errors.New("invalid client sealed value")
)

type ClientHPKESecret struct{ seed [32]byte }
type ClientHPKEPublic struct{ bytes [1216]byte }
type ClientSigningSecret struct{ seed [32]byte }
type ClientSigningPublic struct{ bytes [32]byte }

func (ClientHPKESecret) String() string       { return "ClientHPKESecret{redacted}" }
func (ClientHPKESecret) GoString() string     { return "secrets.ClientHPKESecret{redacted}" }
func (ClientHPKESecret) LogValue() slog.Value { return slog.StringValue("ClientHPKESecret{redacted}") }
func (ClientHPKESecret) MarshalJSON() ([]byte, error) {
	return []byte(`"ClientHPKESecret{redacted}"`), nil
}
func (ClientSigningSecret) String() string   { return "ClientSigningSecret{redacted}" }
func (ClientSigningSecret) GoString() string { return "secrets.ClientSigningSecret{redacted}" }
func (ClientSigningSecret) LogValue() slog.Value {
	return slog.StringValue("ClientSigningSecret{redacted}")
}
func (ClientSigningSecret) MarshalJSON() ([]byte, error) {
	return []byte(`"ClientSigningSecret{redacted}"`), nil
}

func (k ClientHPKESecret) Encode() string {
	return clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(k.seed[:])
}
func (k ClientHPKEPublic) Encode() string {
	return clientHPKEPublicPrefix + ":" + base64.StdEncoding.EncodeToString(k.bytes[:])
}
func (k ClientSigningSecret) Encode() string {
	return clientSignSecretPrefix + ":" + base64.StdEncoding.EncodeToString(k.seed[:])
}
func (k ClientSigningPublic) Encode() string {
	return clientSignPublicPrefix + ":" + base64.StdEncoding.EncodeToString(k.bytes[:])
}

func GenerateClientHPKESecret() (ClientHPKESecret, error) {
	var k ClientHPKESecret
	if _, err := rand.Read(k.seed[:]); err != nil {
		return ClientHPKESecret{}, fmt.Errorf("generate HPKE secret: %w", err)
	}
	return k, nil
}
func GenerateClientSigningSecret() (ClientSigningSecret, error) {
	var k ClientSigningSecret
	if _, err := rand.Read(k.seed[:]); err != nil {
		return ClientSigningSecret{}, fmt.Errorf("generate signing secret: %w", err)
	}
	return k, nil
}

// ClientKeys contains parsed client keys grouped by kind.
type ClientKeys struct {
	HPKESecrets    []ClientHPKESecret
	HPKEPublics    []ClientHPKEPublic
	SigningSecrets []ClientSigningSecret
	SigningPublics []ClientSigningPublic
}

func (ClientKeys) String() string               { return "ClientKeys{redacted}" }
func (ClientKeys) GoString() string             { return "secrets.ClientKeys{redacted}" }
func (ClientKeys) LogValue() slog.Value         { return slog.StringValue("ClientKeys{redacted}") }
func (ClientKeys) MarshalJSON() ([]byte, error) { return []byte(`"ClientKeys{redacted}"`), nil }

func LoadClientKeys(path string) (ClientKeys, error) {
	f, err := os.Open(path)
	if err != nil {
		return ClientKeys{}, fmt.Errorf("read client key file: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxKeyFile+1))
	if err != nil {
		return ClientKeys{}, fmt.Errorf("read client key file: %w", err)
	}
	return ParseClientKeys(data)
}

func ParseClientKeys(data []byte) (ClientKeys, error) {
	var keys ClientKeys
	if len(data) > maxKeyFile {
		return keys, fmt.Errorf("key file exceeds %d bytes", maxKeyFile)
	}
	seen := map[string]bool{}
	for i, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		prefix, encoded, ok := strings.Cut(line, ":")
		if !ok {
			return ClientKeys{}, fmt.Errorf("key file line %d: invalid key entry", i+1)
		}
		encoded = strings.TrimSpace(strings.SplitN(encoded, " ", 2)[0])
		want := map[string]int{clientHPKESecretPrefix: 32, clientHPKEPublicPrefix: 1216, clientSignSecretPrefix: 32, clientSignPublicPrefix: 32}[prefix]
		if want == 0 {
			return ClientKeys{}, fmt.Errorf("key file line %d: unknown key kind", i+1)
		}
		b, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || base64.StdEncoding.EncodeToString(b) != encoded {
			return ClientKeys{}, fmt.Errorf("key file line %d: invalid base64", i+1)
		}
		if len(b) != want {
			return ClientKeys{}, fmt.Errorf("key file line %d: wrong key size", i+1)
		}
		dup := prefix + ":" + encoded
		if seen[dup] {
			return ClientKeys{}, fmt.Errorf("key file line %d: duplicate key", i+1)
		}
		seen[dup] = true
		switch prefix {
		case clientHPKESecretPrefix:
			var k ClientHPKESecret
			copy(k.seed[:], b)
			if _, err := hpke.MLKEM768X25519().NewPrivateKey(k.seed[:]); err != nil {
				return ClientKeys{}, fmt.Errorf("key file line %d: invalid key", i+1)
			}
			keys.HPKESecrets = append(keys.HPKESecrets, k)
		case clientHPKEPublicPrefix:
			if _, err := hpke.MLKEM768X25519().NewPublicKey(b); err != nil {
				return ClientKeys{}, fmt.Errorf("key file line %d: invalid key", i+1)
			}
			var k ClientHPKEPublic
			copy(k.bytes[:], b)
			keys.HPKEPublics = append(keys.HPKEPublics, k)
		case clientSignSecretPrefix:
			var k ClientSigningSecret
			copy(k.seed[:], b)
			keys.SigningSecrets = append(keys.SigningSecrets, k)
		case clientSignPublicPrefix:
			var k ClientSigningPublic
			copy(k.bytes[:], b)
			keys.SigningPublics = append(keys.SigningPublics, k)
		}
	}
	if len(seen) == 0 {
		return ClientKeys{}, errors.New("key file contains no keys")
	}
	return keys, nil
}

func (k ClientHPKESecret) Public() ClientHPKEPublic {
	priv, _ := hpke.MLKEM768X25519().NewPrivateKey(k.seed[:])
	var out ClientHPKEPublic
	copy(out.bytes[:], priv.PublicKey().Bytes())
	return out
}
func (k ClientSigningSecret) Public() ClientSigningPublic {
	p := ed25519.NewKeyFromSeed(k.seed[:]).Public().(ed25519.PublicKey)
	var out ClientSigningPublic
	copy(out.bytes[:], p)
	return out
}
func (k ClientHPKEPublic) Fingerprint() string {
	return fingerprint("entitybase/secrets/hpke-public/v1\x00", k.bytes[:], "hpke:")
}
func (k ClientSigningPublic) Fingerprint() string {
	return fingerprint("entitybase/secrets/ed25519-public/v1\x00", k.bytes[:], "ed25519:")
}
func fingerprint(tag string, key []byte, prefix string) string {
	h := sha256.New()
	h.Write([]byte(tag))
	h.Write(key)
	return prefix + fmt.Sprintf("%x", h.Sum(nil)[:16])
}

type ClientBinding struct {
	Binding
	Label string
}
type ClientRecipient struct {
	ID  string `json:"id"`
	Key []byte `json:"key"`
}
type ClientSealed struct {
	Version       int               `json:"version"`
	Suite         string            `json:"suite"`
	Label         string            `json:"label"`
	Ciphertext    []byte            `json:"ciphertext"`
	KeyCommitment []byte            `json:"key_commitment"`
	Signer        string            `json:"signer"`
	Signature     []byte            `json:"signature"`
	Recipients    []ClientRecipient `json:"recipients"`
}

func (s ClientSealed) Validate(b ClientBinding) error {
	return validateClientSealed(s, &b.Label)
}

func validClientID(id, prefix string) bool {
	if len(id) != len(prefix)+32 || !strings.HasPrefix(id, prefix) {
		return false
	}
	for _, c := range id[len(prefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
func validateClientSealed(s ClientSealed, label *string) error {
	if s.Version != clientVersion || s.Suite != clientSuite || (label != nil && s.Label != *label) || len(s.Ciphertext) < nonceSize+16 || len(s.KeyCommitment) != 32 || !validClientID(s.Signer, "ed25519:") || len(s.Signature) != ed25519.SignatureSize || len(s.Recipients) == 0 || len(s.Recipients) > 20 {
		return ErrInvalidClient
	}
	seen := map[string]bool{}
	for _, r := range s.Recipients {
		if !validClientID(r.ID, "hpke:") || seen[r.ID] || len(r.Key) != clientWrappedKeySize {
			return ErrInvalidClient
		}
		seen[r.ID] = true
	}
	return nil
}

func ParseClientSealed(data []byte) (ClientSealed, error) {
	var s ClientSealed
	if !json.Valid(data) {
		return s, ErrInvalidClient
	}
	if err := rejectDuplicateJSONMembers(data); err != nil {
		return s, ErrInvalidClient
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return s, ErrInvalidClient
	}
	allowed := map[string]bool{"version": true, "suite": true, "label": true, "ciphertext": true, "key_commitment": true, "signer": true, "signature": true, "recipients": true}
	if len(raw) != len(allowed) {
		return s, ErrInvalidClient
	}
	for k := range raw {
		if !allowed[k] {
			return s, ErrInvalidClient
		}
	}
	for _, key := range []string{"version", "suite", "label", "ciphertext", "key_commitment", "signer", "signature", "recipients"} {
		if bytes.Equal(bytes.TrimSpace(raw[key]), []byte("null")) {
			return ClientSealed{}, ErrInvalidClient
		}
	}
	if json.Unmarshal(data, &s) != nil || validateClientSealed(s, nil) != nil {
		return ClientSealed{}, ErrInvalidClient
	}
	for _, k := range []string{"ciphertext", "key_commitment", "signature"} {
		var x string
		if json.Unmarshal(raw[k], &x) != nil {
			return ClientSealed{}, ErrInvalidClient
		}
		b, e := base64.StdEncoding.DecodeString(x)
		if e != nil || base64.StdEncoding.EncodeToString(b) != x {
			return ClientSealed{}, ErrInvalidClient
		}
	}
	var recipients []map[string]json.RawMessage
	if json.Unmarshal(raw["recipients"], &recipients) != nil {
		return ClientSealed{}, ErrInvalidClient
	}
	for _, item := range recipients {
		if len(item) != 2 || item["id"] == nil || item["key"] == nil {
			return ClientSealed{}, ErrInvalidClient
		}
		var encoded string
		if json.Unmarshal(item["key"], &encoded) != nil {
			return ClientSealed{}, ErrInvalidClient
		}
		decoded, e := base64.StdEncoding.DecodeString(encoded)
		if e != nil || len(decoded) != clientWrappedKeySize || base64.StdEncoding.EncodeToString(decoded) != encoded {
			return ClientSealed{}, ErrInvalidClient
		}
	}
	return s, nil
}

// SplitClientSealed stores the signed envelope separately from its wrapped keys.
func SplitClientSealed(s ClientSealed) ([]byte, []ClientRecipient, error) {
	if validateClientSealed(s, nil) != nil {
		return nil, nil, ErrInvalidClient
	}
	recipients := append([]ClientRecipient(nil), s.Recipients...)
	s.Recipients = nil
	b, err := json.Marshal(s)
	return b, recipients, err
}

func JoinClientSealed(ciphertext []byte, recipients []ClientRecipient) (ClientSealed, error) {
	var s ClientSealed
	if err := json.Unmarshal(ciphertext, &s); err != nil {
		return s, ErrInvalidClient
	}
	s.Recipients = append([]ClientRecipient(nil), recipients...)
	if validateClientSealed(s, nil) != nil {
		return ClientSealed{}, ErrInvalidClient
	}
	return s, nil
}
func rejectDuplicateJSONMembers(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	if err := scanJSONValue(d); err != nil {
		return err
	}
	if d.Decode(new(any)) == nil {
		return ErrInvalidClient
	}
	return nil
}
func scanJSONValue(d *json.Decoder) error {
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			kt, e := d.Token()
			if e != nil {
				return e
			}
			k, ok := kt.(string)
			if !ok || seen[k] {
				return ErrInvalidClient
			}
			seen[k] = true
			if e = scanJSONValue(d); e != nil {
				return e
			}
		}
		end, e := d.Token()
		if e != nil || end != json.Delim('}') {
			return ErrInvalidClient
		}
	case json.Delim('['):
		for d.More() {
			if err := scanJSONValue(d); err != nil {
				return err
			}
		}
		end, e := d.Token()
		if e != nil || end != json.Delim(']') {
			return ErrInvalidClient
		}
	case json.Delim('}'), json.Delim(']'):
		return ErrInvalidClient
	}
	return nil
}

func SealClient(b ClientBinding, value []byte, recipients []ClientHPKEPublic, signKey ClientSigningSecret) (ClientSealed, error) {
	if len(recipients) == 0 || len(recipients) > 20 {
		return ClientSealed{}, ErrInvalidClient
	}
	dataKey := make([]byte, 32)
	if _, e := rand.Read(dataKey); e != nil {
		return ClientSealed{}, ErrInvalidClient
	}
	commit := commitment(dataKey)
	nonce := make([]byte, nonceSize)
	if _, e := rand.Read(nonce); e != nil {
		return ClientSealed{}, ErrInvalidClient
	}
	aead, e := newAEAD(dataKey)
	if e != nil {
		return ClientSealed{}, e
	}
	s := ClientSealed{Version: clientVersion, Suite: clientSuite, Label: b.Label, Ciphertext: nonce, KeyCommitment: commit, Signer: signKey.Public().Fingerprint()}
	s.Ciphertext = aead.Seal(nonce, nonce, value, clientAAD("value", b, commit))
	seen := map[string]bool{}
	for _, pub := range recipients {
		id := pub.Fingerprint()
		if seen[id] {
			return ClientSealed{}, ErrInvalidClient
		}
		seen[id] = true
		recipient, err := wrapClientKey(b, commit, id, pub, dataKey)
		if err != nil {
			return ClientSealed{}, err
		}
		s.Recipients = append(s.Recipients, recipient)
	}
	s.Signature = ed25519.Sign(ed25519.NewKeyFromSeed(signKey.seed[:]), clientSignedMessage(b, s))
	return s, nil
}

func OpenClient(b ClientBinding, s ClientSealed, identity ClientHPKESecret, trustedSigners []ClientSigningPublic) ([]byte, error) {
	key, e := unwrapClientKey(b, s, identity, trustedSigners)
	if e != nil {
		return nil, e
	}
	plain, e := openGCM(key, s.Ciphertext, clientAAD("value", b, s.KeyCommitment))
	if e != nil {
		return nil, ErrInvalidClient
	}
	return plain, nil
}
func RewrapClient(b ClientBinding, s ClientSealed, identity ClientHPKESecret, trustedSigners []ClientSigningPublic, recipients []ClientHPKEPublic) (ClientSealed, error) {
	key, e := unwrapClientKey(b, s, identity, trustedSigners)
	if e != nil {
		return ClientSealed{}, e
	}
	if len(recipients) == 0 || len(recipients) > 20 {
		return ClientSealed{}, ErrInvalidClient
	}
	out := s
	out.Recipients = nil
	seen := map[string]bool{}
	for _, pub := range recipients {
		id := pub.Fingerprint()
		if seen[id] {
			return ClientSealed{}, ErrInvalidClient
		}
		seen[id] = true
		recipient, err := wrapClientKey(b, s.KeyCommitment, id, pub, key)
		if err != nil {
			return ClientSealed{}, err
		}
		out.Recipients = append(out.Recipients, recipient)
	}
	return out, nil
}

func wrapClientKey(b ClientBinding, commit []byte, id string, pub ClientHPKEPublic, key []byte) (ClientRecipient, error) {
	pk, err := hpke.MLKEM768X25519().NewPublicKey(pub.bytes[:])
	if err != nil {
		return ClientRecipient{}, fmt.Errorf("parse HPKE public key: %w", err)
	}
	enc, sender, err := hpke.NewSender(pk, hpke.HKDFSHA256(), hpke.AES256GCM(), clientAAD("hpke", b, commit, id))
	if err != nil {
		return ClientRecipient{}, fmt.Errorf("create HPKE sender: %w", err)
	}
	wrapped, err := sender.Seal(nil, key)
	if err != nil {
		return ClientRecipient{}, fmt.Errorf("wrap client key: %w", err)
	}
	return ClientRecipient{ID: id, Key: append(enc, wrapped...)}, nil
}
func unwrapClientKey(b ClientBinding, s ClientSealed, identity ClientHPKESecret, trustedSigners []ClientSigningPublic) ([]byte, error) {
	if s.Validate(b) != nil {
		return nil, ErrInvalidClient
	}
	trusted := false
	for _, p := range trustedSigners {
		if p.Fingerprint() == s.Signer {
			trusted = true
			if !ed25519.Verify(ed25519.PublicKey(p.bytes[:]), clientSignedMessage(b, s), s.Signature) {
				return nil, ErrInvalidClient
			}
			break
		}
	}
	if !trusted {
		return nil, ErrUntrustedSigner
	}
	id := identity.Public().Fingerprint()
	for _, r := range s.Recipients {
		if r.ID == id {
			priv, e := hpke.MLKEM768X25519().NewPrivateKey(identity.seed[:])
			if e != nil {
				return nil, ErrInvalidClient
			}
			if len(r.Key) < clientHPKEEncSize+16 {
				return nil, ErrInvalidClient
			}
			rec, e := hpke.NewRecipient(r.Key[:clientHPKEEncSize], priv, hpke.HKDFSHA256(), hpke.AES256GCM(), clientAAD("hpke", b, s.KeyCommitment, id))
			if e != nil {
				return nil, ErrInvalidClient
			}
			key, e := rec.Open(nil, r.Key[clientHPKEEncSize:])
			if e != nil || len(key) != 32 || subtle.ConstantTimeCompare(commitment(key), s.KeyCommitment) != 1 {
				return nil, ErrInvalidClient
			}
			return key, nil
		}
	}
	return nil, ErrNoIdentityKey
}
func clientSignedMessage(b ClientBinding, s ClientSealed) []byte {
	return clientAAD("signature", b, s.KeyCommitment, string(s.Ciphertext))
}

func commitment(key []byte) []byte {
	h := sha256.New()
	h.Write([]byte("entitybase/secrets/client-key-commitment/v2\x00"))
	h.Write(key)
	return h.Sum(nil)
}
func clientAAD(purpose string, b ClientBinding, commit []byte, extra ...string) []byte {
	parts := [][]byte{[]byte(purpose), []byte("2"), []byte(clientSuite), []byte(b.Tenant), []byte(b.Entity), []byte(b.Record), []byte(b.Field), []byte(b.Label), commit}
	for _, x := range extra {
		parts = append(parts, []byte(x))
	}
	var out []byte
	for _, p := range parts {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		out = append(out, n[:]...)
		out = append(out, p...)
	}
	return out
}
