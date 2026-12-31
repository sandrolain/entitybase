package secrets

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testClientKeys(t *testing.T, n byte) (ClientHPKESecret, ClientHPKEPublic, ClientSigningSecret, ClientSigningPublic) {
	t.Helper()
	seed := bytes.Repeat([]byte{n}, 32)
	keys, err := ParseClientKeys([]byte(clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(seed) + "\n" + clientSignSecretPrefix + ":" + base64.StdEncoding.EncodeToString(seed)))
	if err != nil {
		t.Fatal(err)
	}
	return keys.HPKESecrets[0], keys.HPKESecrets[0].Public(), keys.SigningSecrets[0], keys.SigningSecrets[0].Public()
}

func TestClientSealOpenTamperAndRewrap(t *testing.T) {
	id1, pub1, sign, signPub := testClientKeys(t, 1)
	id2, pub2, _, _ := testClientKeys(t, 2)
	id3, pub3, _, _ := testClientKeys(t, 3)
	b := ClientBinding{Binding: Binding{Tenant: "t", Entity: "e", Record: "r", Field: "f"}, Label: "name"}
	sealed, err := SealClient(b, []byte("secret payload"), []ClientHPKEPublic{pub1, pub2}, sign)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []ClientHPKESecret{id1, id2} {
		got, e := OpenClient(b, sealed, id, []ClientSigningPublic{signPub})
		if e != nil || string(got) != "secret payload" {
			t.Fatalf("open: %q, %v", got, e)
		}
	}
	for _, field := range []struct {
		name string
		data []byte
	}{
		{"ciphertext", sealed.Ciphertext}, {"commitment", sealed.KeyCommitment},
		{"signature", sealed.Signature}, {"wrapped key", sealed.Recipients[0].Key},
	} {
		for i := range field.data {
			bad := cloneClientSealed(sealed)
			switch field.name {
			case "ciphertext":
				bad.Ciphertext[i] ^= 1
			case "commitment":
				bad.KeyCommitment[i] ^= 1
			case "signature":
				bad.Signature[i] ^= 1
			case "wrapped key":
				bad.Recipients[0].Key[i] ^= 1
			}
			if _, e := OpenClient(b, bad, id1, []ClientSigningPublic{signPub}); e == nil {
				t.Fatalf("tampering accepted in %s byte %d", field.name, i)
			}
		}
	}
	badLabel := cloneClientSealed(sealed)
	badLabel.Label = "other"
	if _, e := OpenClient(b, badLabel, id1, []ClientSigningPublic{signPub}); e == nil {
		t.Fatal("label tampering accepted")
	}
	for _, changed := range []ClientBinding{{Binding: Binding{Tenant: "x", Entity: "e", Record: "r", Field: "f"}, Label: "name"}, {Binding: Binding{Tenant: "t", Entity: "x", Record: "r", Field: "f"}, Label: "name"}, {Binding: Binding{Tenant: "t", Entity: "e", Record: "x", Field: "f"}, Label: "name"}, {Binding: Binding{Tenant: "t", Entity: "e", Record: "r", Field: "x"}, Label: "name"}, {Binding: b.Binding, Label: "x"}} {
		if _, e := OpenClient(changed, sealed, id1, []ClientSigningPublic{signPub}); e == nil {
			t.Fatal("binding mismatch accepted")
		}
	}
	if _, e := OpenClient(b, sealed, id3, []ClientSigningPublic{signPub}); !errors.Is(e, ErrNoIdentityKey) {
		t.Fatalf("wrong identity: %v", e)
	}
	if _, e := OpenClient(b, sealed, id1, nil); !errors.Is(e, ErrUntrustedSigner) {
		t.Fatalf("untrusted signer: %v", e)
	}
	other, err := SealClient(b, []byte("other"), []ClientHPKEPublic{pub1}, sign)
	if err != nil {
		t.Fatal(err)
	}
	wrong := cloneClientSealed(sealed)
	wrong.Recipients[0].Key = other.Recipients[0].Key
	if _, e := OpenClient(b, wrong, id1, []ClientSigningPublic{signPub}); e == nil {
		t.Fatal("wrong data key accepted")
	}
	rewrapped, err := RewrapClient(b, sealed, id1, []ClientSigningPublic{signPub}, []ClientHPKEPublic{pub2, pub3})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sealed.Ciphertext, rewrapped.Ciphertext) || !bytes.Equal(sealed.Signature, rewrapped.Signature) || !bytes.Equal(sealed.KeyCommitment, rewrapped.KeyCommitment) {
		t.Fatal("rewrap changed signed contents")
	}
	if _, e := OpenClient(b, rewrapped, id1, []ClientSigningPublic{signPub}); !errors.Is(e, ErrNoIdentityKey) {
		t.Fatalf("removed identity: %v", e)
	}
	for _, id := range []ClientHPKESecret{id2, id3} {
		if got, e := OpenClient(b, rewrapped, id, []ClientSigningPublic{signPub}); e != nil || string(got) != "secret payload" {
			t.Fatalf("rewrapped open: %q, %v", got, e)
		}
	}
}

func cloneClientSealed(s ClientSealed) ClientSealed {
	out := s
	out.Ciphertext = append([]byte(nil), s.Ciphertext...)
	out.KeyCommitment = append([]byte(nil), s.KeyCommitment...)
	out.Signature = append([]byte(nil), s.Signature...)
	out.Recipients = append([]ClientRecipient(nil), s.Recipients...)
	for i := range out.Recipients {
		out.Recipients[i].Key = append([]byte(nil), s.Recipients[i].Key...)
	}
	return out
}

func TestClientKeyFile(t *testing.T) {
	_, p1, _, sp := testClientKeys(t, 4)
	id, _, _, _ := testClientKeys(t, 5)
	lines := clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(id.seed[:]) + " # identity\n" + clientHPKEPublicPrefix + ":" + base64.StdEncoding.EncodeToString(p1.bytes[:]) + "\n" + clientSignPublicPrefix + ":" + base64.StdEncoding.EncodeToString(sp.bytes[:]) + "\n"
	keys, err := ParseClientKeys([]byte("# comment\n\n" + lines))
	if err != nil || len(keys.HPKESecrets) != 1 || len(keys.HPKEPublics) != 1 {
		t.Fatalf("parse key file: %#v %v", keys, err)
	}
	for _, bad := range []string{clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(id.seed[:]) + "\n" + clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(id.seed[:]), clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString([]byte("short")), "WRONG:" + base64.StdEncoding.EncodeToString(id.seed[:])} {
		if _, e := ParseClientKeys([]byte(bad)); e == nil {
			t.Fatal("bad key file accepted")
		}
	}
	tooBig := make([]byte, maxKeyFile+1)
	if _, e := ParseClientKeys(tooBig); e == nil {
		t.Fatal("oversized key file accepted")
	}
}

func TestClientSealedFixedVector(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "client-sealed-v2.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseClientSealed(data)
	if err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{7}, 32)
	keys, err := ParseClientKeys([]byte(clientHPKESecretPrefix + ":" + base64.StdEncoding.EncodeToString(seed) + "\n" + clientSignPublicPrefix + ":" + base64.StdEncoding.EncodeToString(mustSignPublic(t, 7))))
	if err != nil {
		t.Fatal(err)
	}
	b := ClientBinding{Binding: Binding{Tenant: "vector-tenant", Entity: "vector-entity", Record: "vector-record", Field: "vector-field"}, Label: "vector-label"}
	got, err := OpenClient(b, s, keys.HPKESecrets[0], keys.SigningPublics)
	if err != nil || string(got) != "fixed vector value" {
		t.Fatalf("vector open: %q, %v", got, err)
	}
	var reencoded bytes.Buffer
	if err = json.NewEncoder(&reencoded).Encode(s); err != nil {
		t.Fatal(err)
	}
}

func TestParseClientSealedDepthAndTypes(t *testing.T) {
	if _, err := ParseClientSealed(bytes.Repeat([]byte{'['}, 5<<20)); err == nil {
		t.Fatal("deep invalid JSON accepted")
	}
	_, pub, sign, _ := testClientKeys(t, 10)
	binding := ClientBinding{Binding: Binding{Tenant: "t", Entity: "e", Record: "r", Field: "f"}, Label: "l"}
	valid, err := SealClient(binding, []byte("x"), []ClientHPKEPublic{pub}, sign)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]any
	if err = json.Unmarshal(encoded, &object); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct {
		field string
		value any
	}{
		{"label", nil}, {"label", 7}, {"signer", nil}, {"signer", 7},
		{"signer", "ed25519:" + strings.Repeat("A", 32)},
	} {
		bad := make(map[string]any, len(object))
		for k, v := range object {
			bad[k] = v
		}
		bad[change.field] = change.value
		data, e := json.Marshal(bad)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = ParseClientSealed(data); e == nil {
			t.Fatalf("wrong %s accepted: %v", change.field, change.value)
		}
	}
	bad := make(map[string]any, len(object))
	for k, v := range object {
		bad[k] = v
	}
	recipients := bad["recipients"].([]any)
	item := recipients[0].(map[string]any)
	item["id"] = nil
	data, err := json.Marshal(bad)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ParseClientSealed(data); err == nil {
		t.Fatal("null recipient id accepted")
	}
}

func TestClientKeyGenerateEncodeAndRedaction(t *testing.T) {
	hpkeSecret, err := GenerateClientHPKESecret()
	if err != nil {
		t.Fatal(err)
	}
	signSecret, err := GenerateClientSigningSecret()
	if err != nil {
		t.Fatal(err)
	}
	hpkePublic, signPublic := hpkeSecret.Public(), signSecret.Public()
	encoded := hpkeSecret.Encode() + "\n" + hpkePublic.Encode() + "\n" + signSecret.Encode() + "\n" + signPublic.Encode()
	keys, err := ParseClientKeys([]byte(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if keys.HPKESecrets[0].Public().Fingerprint() != hpkePublic.Fingerprint() || keys.SigningSecrets[0].Public().Fingerprint() != signPublic.Fingerprint() {
		t.Fatal("generate/encode/parse changed fingerprint")
	}
	for _, got := range []string{fmt.Sprintf("%v", hpkeSecret), fmt.Sprintf("%+v", hpkeSecret), fmt.Sprintf("%#v", hpkeSecret), fmt.Sprintf("%v", signSecret), fmt.Sprintf("%+v", signSecret), fmt.Sprintf("%#v", signSecret), fmt.Sprintf("%v", keys), fmt.Sprintf("%+v", keys), fmt.Sprintf("%#v", keys)} {
		if strings.Contains(got, fmt.Sprintf("%x", hpkeSecret.seed)) || strings.Contains(got, fmt.Sprintf("%x", signSecret.seed)) || strings.Contains(got, base64.StdEncoding.EncodeToString(hpkeSecret.seed[:])) || strings.Contains(got, base64.StdEncoding.EncodeToString(signSecret.seed[:])) {
			t.Fatalf("secret leaked: %s", got)
		}
	}
	for _, value := range []any{hpkeSecret, signSecret, keys} {
		printed, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(printed), fmt.Sprintf("%x", hpkeSecret.seed)) || strings.Contains(string(printed), fmt.Sprintf("%x", signSecret.seed)) {
			t.Fatalf("JSON leaked secret: %s", printed)
		}
		var log bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&log, nil))
		logger.Info("keys", "value", value)
		if strings.Contains(log.String(), base64.StdEncoding.EncodeToString(hpkeSecret.seed[:])) || strings.Contains(log.String(), base64.StdEncoding.EncodeToString(signSecret.seed[:])) {
			t.Fatalf("log leaked secret: %s", log.String())
		}
	}
}

func TestClientUntrustedSignerReusesTrustedFingerprint(t *testing.T) {
	id, pub, trusted, trustedPub := testClientKeys(t, 11)
	_, _, attacker, _ := testClientKeys(t, 12)
	b := ClientBinding{Binding: Binding{Tenant: "t", Entity: "e", Record: "r", Field: "f"}, Label: "l"}
	s, err := SealClient(b, []byte("x"), []ClientHPKEPublic{pub}, attacker)
	if err != nil {
		t.Fatal(err)
	}
	s.Signer = trustedPub.Fingerprint()
	s.Signature = ed25519.Sign(ed25519.NewKeyFromSeed(attacker.seed[:]), clientSignedMessage(b, s))
	if _, err := OpenClient(b, s, id, []ClientSigningPublic{trusted.Public()}); !errors.Is(err, ErrInvalidClient) {
		t.Fatalf("reused trusted fingerprint: %v", err)
	}
}

func mustSignPublic(t *testing.T, n byte) []byte {
	t.Helper()
	_, _, _, p := testClientKeys(t, n)
	return p.bytes[:]
}

func FuzzParseClientSealed(f *testing.F) {
	valid, err := os.ReadFile(filepath.Join("testdata", "client-sealed-v2.json"))
	if err == nil {
		f.Add(valid)
	}
	f.Add([]byte(`{"version":2,"suite":"mlkem768x25519-hkdfsha256-aes256gcm","label":"x","ciphertext":"","key_commitment":"","signer":"x","signature":"","recipients":[]}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = ParseClientSealed(data) })
}
