package secrets

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func testKeyring(t *testing.T, keys ...string) *Keyring {
	t.Helper()
	kr, err := Parse([]byte(strings.Join(keys, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	return kr
}

func keyText(value byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{value}, keySize))
}

func TestSealOpenAndSizes(t *testing.T) {
	kr := testKeyring(t, keyText(1))
	binding := Binding{"tenant", "entity", "record", "field"}
	value := []byte("1234567890123456789")
	a, err := kr.Seal(binding, value)
	if err != nil {
		t.Fatal(err)
	}
	b, err := kr.Seal(binding, value)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(a.Ciphertext, b.Ciphertext) || bytes.Equal(a.WrappedKey, b.WrappedKey) {
		t.Fatal("seals unexpectedly match")
	}
	if len(a.Ciphertext) != 47 || len(a.WrappedKey) != 60 {
		t.Fatalf("got sizes %d and %d", len(a.Ciphertext), len(a.WrappedKey))
	}
	got, err := kr.Open(binding, a)
	if err != nil || !bytes.Equal(got, value) {
		t.Fatalf("Open() = %q, %v", got, err)
	}
}

func TestBindingAuthentication(t *testing.T) {
	kr := testKeyring(t, keyText(2))
	binding := Binding{"ab", "c", "d", "e"}
	sealed, err := kr.Seal(binding, []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	variants := []Binding{
		{"xb", "c", "d", "e"}, {"ab", "x", "d", "e"},
		{"ab", "c", "x", "e"}, {"ab", "c", "d", "x"},
	}
	for _, variant := range variants {
		if _, err := kr.Open(variant, sealed); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Open(%+v) error = %v", variant, err)
		}
	}
	// These tuples have the same naive delimiter-free concatenation.
	left := Binding{"ab", "c", "d", "e"}
	right := Binding{"a", "bc", "d", "e"}
	if _, err := kr.Open(right, mustSeal(t, kr, left, []byte("secret"))); !errors.Is(err, ErrInvalid) {
		t.Fatalf("ambiguous binding error = %v", err)
	}
}

func mustSeal(t *testing.T, kr *Keyring, b Binding, value []byte) Sealed {
	t.Helper()
	s, err := kr.Seal(b, value)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTamperingAndWrongKey(t *testing.T) {
	kr := testKeyring(t, keyText(3))
	s := mustSeal(t, kr, Binding{}, []byte("secret"))
	for name, original := range map[string][]byte{"ciphertext": s.Ciphertext, "wrapped key": s.WrappedKey} {
		for i := range original {
			copyValue := s
			if name == "ciphertext" {
				copyValue.Ciphertext = append([]byte(nil), original...)
				copyValue.Ciphertext[i] ^= 1
			} else {
				copyValue.WrappedKey = append([]byte(nil), original...)
				copyValue.WrappedKey[i] ^= 1
			}
			if _, err := kr.Open(Binding{}, copyValue); !errors.Is(err, ErrInvalid) {
				t.Fatalf("tampered %s byte %d: %v", name, i, err)
			}
		}
	}
	wrong := testKeyring(t, keyText(4))
	if _, err := wrong.Open(Binding{}, s); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("wrong key error = %v", err)
	}
	for _, bad := range []Sealed{{}, {Version: 2, Mode: mode}, {Version: version, Mode: "other"}} {
		if _, err := kr.Open(Binding{}, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid metadata error = %v", err)
		}
	}
	for _, short := range [][]byte{nil, {}, make([]byte, nonceSize+15)} {
		bad := s
		bad.Ciphertext = short
		if _, err := kr.Open(Binding{}, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("short ciphertext error = %v", err)
		}
		bad.Ciphertext = s.Ciphertext
		bad.WrappedKey = short
		if _, err := kr.Open(Binding{}, bad); !errors.Is(err, ErrInvalid) {
			t.Fatalf("short wrapped key error = %v", err)
		}
	}
}

func TestRotationAndRewrapNilCiphertext(t *testing.T) {
	oldText, newText := keyText(5), keyText(6)
	old := testKeyring(t, oldText)
	sealed := mustSeal(t, old, Binding{"t", "e", "r", "f"}, []byte("secret"))
	rotated := testKeyring(t, newText, oldText)
	rewrapped, changed, err := rotated.Rewrap(Binding{"t", "e", "r", "f"}, sealed)
	if err != nil || !changed || rewrapped.Recipient != rotated.PrimaryRecipient() {
		t.Fatalf("Rewrap() = %v, %v, %v", rewrapped.Recipient, changed, err)
	}
	if !bytes.Equal(rewrapped.Ciphertext, sealed.Ciphertext) {
		t.Fatal("Rewrap changed ciphertext")
	}
	newOnly := testKeyring(t, newText)
	got, err := newOnly.Open(Binding{"t", "e", "r", "f"}, rewrapped)
	if err != nil || string(got) != "secret" {
		t.Fatalf("Open after rotation = %q, %v", got, err)
	}
	if _, _, err := newOnly.Rewrap(Binding{}, sealed); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("old recipient error = %v", err)
	}
	nilCipher := sealed
	nilCipher.Ciphertext = nil
	if _, changed, err := rotated.Rewrap(Binding{"t", "e", "r", "f"}, nilCipher); err != nil || !changed {
		t.Fatalf("Rewrap nil ciphertext = %v, %v", changed, err)
	}
	unchanged, changed, err := rotated.Rewrap(Binding{"t", "e", "r", "f"}, rewrapped)
	if err != nil || changed || !bytes.Equal(unchanged.WrappedKey, rewrapped.WrappedKey) {
		t.Fatalf("primary Rewrap = %v, %v", changed, err)
	}
}

func TestKeyFileParsing(t *testing.T) {
	valid := keyText(7)
	if _, err := Parse([]byte(" \n  " + valid + "  \r\n")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		data string
		want string
	}{
		{"", "no keys"},
		{" \n", "no keys"},
		{"bad-secret-line", "line 1"},
		{base64.StdEncoding.EncodeToString([]byte("short")), "line 1"},
		{valid + "\n" + valid, "line 2"},
	}
	for _, tc := range cases {
		_, err := Parse([]byte(tc.data))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Parse(%q) error = %v, want %q", tc.data, err, tc.want)
		}
		if strings.Contains(fmt.Sprint(err), "bad-secret-line") {
			t.Errorf("error leaked key line: %v", err)
		}
	}
	if _, err := Parse(make([]byte, maxKeyFile+1)); err == nil {
		t.Fatal("oversized file accepted")
	}
	generated, err := base64.StdEncoding.DecodeString(GenerateKey())
	if err != nil || len(generated) != keySize {
		t.Fatalf("GenerateKey() decoded length = %d, %v", len(generated), err)
	}
}

func TestLoadWarnsForReadableKeyFile(t *testing.T) {
	path := t.TempDir() + "/keys"
	if err := os.WriteFile(path, []byte(keyText(11)), 0644); err != nil {
		t.Fatal(err)
	}
	var logOutput bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logOutput, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	kr, err := Load(path)
	if err != nil || kr.PrimaryRecipient() == "" {
		t.Fatalf("Load() = %v, %v", kr, err)
	}
	if !strings.Contains(logOutput.String(), "readable by group or others") {
		t.Fatalf("missing permissions warning: %s", logOutput.String())
	}
}

func TestKeyringPrintingDoesNotExposeKeys(t *testing.T) {
	key := keyText(8)
	kr := testKeyring(t, key)
	for i, rendered := range []string{fmt.Sprintf("%v", kr), fmt.Sprintf("%+v", kr), fmt.Sprintf("%#v", kr)} {
		if strings.Contains(rendered, key) {
			t.Fatalf("fmt exposed key: %s", rendered)
		}
		want := []string{"Keyring{redacted}", "Keyring{redacted}", "secrets.Keyring{redacted}"}[i]
		if rendered != want {
			t.Fatalf("fmt output = %q, want %q", rendered, want)
		}
	}
	if got := fmt.Sprintf("%#v", *kr); got != "secrets.Keyring{redacted}" {
		t.Fatalf("formatted value = %q", got)
	}
	data, err := json.Marshal(kr)
	if err != nil || bytes.Contains(data, []byte(key)) {
		t.Fatalf("JSON exposed key: %s, %v", data, err)
	}
	var logOutput bytes.Buffer
	slog.New(slog.NewTextHandler(&logOutput, nil)).Info("test", "keyring", kr)
	if strings.Contains(logOutput.String(), key) || strings.Contains(logOutput.String(), "8, 8") {
		t.Fatalf("slog exposed key: %s", logOutput.String())
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte(keyText(9)))
	f.Add([]byte("bad"))
	f.Fuzz(func(t *testing.T, data []byte) {
		kr, err := Parse(data)
		if err == nil && (kr == nil || len(kr.keys) == 0) {
			t.Fatal("Parse succeeded without keys")
		}
	})
}

func FuzzOpen(f *testing.F) {
	kr, _ := Parse([]byte(keyText(10)))
	sealed, _ := kr.Seal(Binding{"t", "e", "r", "f"}, []byte("value"))
	f.Add(sealed.Ciphertext, sealed.WrappedKey, sealed.Recipient, uint8(version), mode)
	f.Add([]byte(nil), []byte(nil), "", uint8(0), "")
	f.Fuzz(func(t *testing.T, ciphertext, wrapped []byte, recipient string, v uint8, m string) {
		_, _ = kr.Open(Binding{"t", "e", "r", "f"}, Sealed{Version: int(v), Mode: m, Ciphertext: ciphertext, Recipient: recipient, WrappedKey: wrapped})
	})
}
