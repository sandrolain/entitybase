package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/secrets"
)

type secretRoundTrip func(*http.Request) (*http.Response, error)

func (f secretRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func secretResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func runSecrets(args []string, input string) (string, error) {
	cmd := root()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(input))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSecretsKeygen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	out, err := runSecrets([]string{"secrets", "keygen", path}, "")
	if err != nil {
		t.Fatal(err)
	}
	if out != path+"\n" {
		t.Fatalf("output = %q", out)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
	if _, err := runSecrets([]string{"secrets", "keygen", path}, ""); err == nil {
		t.Fatal("expected refusal to overwrite")
	}
}

func TestSecretsClientKeygenAndPublicKey(t *testing.T) {
	for _, flag := range []string{"--client", "--sign"} {
		path := filepath.Join(t.TempDir(), "key")
		out, err := runSecrets([]string{"secrets", "keygen", flag, path}, "")
		if err != nil {
			t.Fatal(err)
		}
		keyData, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if len(keyData) == 0 || strings.Contains(out, strings.TrimSpace(string(keyData))) || !strings.Contains(out, "fingerprint") && strings.Count(out, "\n") < 2 {
			t.Fatalf("unsafe or incomplete keygen output %q", out)
		}
		for _, stream := range []string{out, errString(err)} {
			if strings.Contains(stream, strings.TrimSpace(string(keyData))) {
				t.Fatal("private key leaked")
			}
		}
		pubOut, err := runSecrets([]string{"secrets", "public-key", path}, "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(pubOut, strings.TrimSpace(string(keyData))) {
			t.Fatal("public-key leaked private key")
		}
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestSecretsClientPublicKeyPrintsAllPrivateEntries(t *testing.T) {
	h, _ := secrets.GenerateClientHPKESecret()
	s, _ := secrets.GenerateClientSigningSecret()
	path := filepath.Join(t.TempDir(), "mixed.keys")
	if err := os.WriteFile(path, []byte(h.Encode()+"\n"+s.Encode()+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := runSecrets([]string{"secrets", "public-key", path}, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, h.Public().Encode()) || !strings.Contains(out, s.Public().Encode()) || strings.Contains(out, h.Encode()) || strings.Contains(out, s.Encode()) {
		t.Fatalf("unexpected public-key output %q", out)
	}
}

func TestSecretsSetInputRefusals(t *testing.T) {
	for _, tc := range []struct{ name, input, flag, want string }{
		{"empty", "", "", "empty"}, {"invalid utf8", string([]byte{0xff}), "", "UTF-8"},
		{"too large", strings.Repeat("x", 64<<10+1), "", "64 KiB"}, {"keep newline empty", "", "--keep-newline", "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"secrets", "set", "r", "--entity", "things", "--field", "password"}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			out, err := runSecrets(args, tc.input)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("output %q, err %v", out, err)
			}
		})
	}
}

func TestSecretsSetUsesTransportAndStripsNewline(t *testing.T) {
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	var body string
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":3,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"server","stored_mode":"server"}]}`), nil
		}
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		return secretResponse(204, ""), nil
	})
	out, err := runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password"}, "private-value\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if out != "" || body != `{"value":"private-value"}` {
		t.Fatalf("output %q body %q", out, body)
	}
}

func TestSecretsSetSealedRoundTripAndPrecondition(t *testing.T) {
	identity, err := secrets.GenerateClientHPKESecret()
	if err != nil {
		t.Fatal(err)
	}
	signer, err := secrets.GenerateClientSigningSecret()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secrets.SealClient(secrets.ClientBinding{Binding: secrets.Binding{Tenant: "tenant-a", Entity: "things", Record: "id1", Field: "password"}, Label: "r"}, []byte("opened"), []secrets.ClientHPKEPublic{identity.Public()}, signer)
	if err != nil {
		t.Fatal(err)
	}
	open, err := secrets.OpenClient(secrets.ClientBinding{Binding: secrets.Binding{Tenant: "tenant-a", Entity: "things", Record: "id1", Field: "password"}, Label: "r"}, sealed, identity, []secrets.ClientSigningPublic{signer.Public()})
	if err != nil || string(open) != "opened" {
		t.Fatalf("OpenClient = %q, %v", open, err)
	}

	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	queries := 0
	var gotBody []byte
	var gotMatch string
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			queries++
			return secretResponse(200, `{"items":[{"id":"id1","revision":7,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","recovery":"`+identity.Public().Fingerprint()+`"}],"tenant":"tenant-a"}`), nil
		}
		gotBody, _ = io.ReadAll(r.Body)
		gotMatch = r.Header.Get("If-Match")
		return secretResponse(http.StatusNoContent, ""), nil
	})
	recipientsPath := filepath.Join(t.TempDir(), "recipients")
	signPath := filepath.Join(t.TempDir(), "signer")
	_ = os.WriteFile(recipientsPath, []byte(identity.Public().Encode()+"\n"), 0600)
	_ = os.WriteFile(signPath, []byte(signer.Encode()+"\n"), 0600)
	_, err = runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password", "--tenant", "tenant-a", "--recipients", recipientsPath, "--sign-key", signPath}, "ignored")
	if err != nil {
		t.Fatal(err)
	}
	if queries != 1 || gotMatch != `"7"` {
		t.Fatalf("queries=%d If-Match=%q", queries, gotMatch)
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(gotBody, &body) != nil || len(body) != 1 || len(body["sealed"]) == 0 {
		t.Fatalf("body = %s", gotBody)
	}

	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":7,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"server"}]}`), nil
		}
		return secretResponse(http.StatusPreconditionFailed, `{"title":"stale"}`), nil
	})
	_, err = runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password"}, "plain")
	if err == nil || !strings.Contains(err.Error(), "412") {
		t.Fatalf("412 error = %v", err)
	}
}

func TestSecretsSetRejectsClientOptionsForServerFieldAndMissingRecovery(t *testing.T) {
	identity, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	recipientsPath := filepath.Join(t.TempDir(), "recipients")
	signPath := filepath.Join(t.TempDir(), "signer")
	_ = os.WriteFile(recipientsPath, []byte(identity.Public().Encode()+"\n"), 0600)
	_ = os.WriteFile(signPath, []byte(signer.Encode()+"\n"), 0600)
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		return secretResponse(200, `{"items":[{"field":"password","mode":"server"}]}`), nil
	})
	_, err := runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password", "--recipients", recipientsPath, "--sign-key", signPath}, "value")
	if err == nil || !strings.Contains(err.Error(), "require a client field") {
		t.Fatalf("server field error = %v", err)
	}

	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		return secretResponse(200, `{"items":[{"field":"password","mode":"client","recovery":"not-present"}]}`), nil
	})
	_, err = runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password", "--recipients", recipientsPath, "--sign-key", signPath}, "value")
	if err == nil || !strings.Contains(err.Error(), "recovery key fingerprint is missing") {
		t.Fatalf("missing recovery error = %v", err)
	}
}

func TestSecretsExecRejectsHostileAnswersBeforeExec(t *testing.T) {
	identity, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	otherSigner, _ := secrets.GenerateClientSigningSecret()
	identityPath := filepath.Join(t.TempDir(), "identity")
	writersPath := filepath.Join(t.TempDir(), "writers")
	_ = os.WriteFile(identityPath, []byte(identity.Encode()+"\n"), 0600)
	_ = os.WriteFile(writersPath, []byte(signer.Public().Encode()+"\n"), 0600)
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "tenant-a", Entity: "things", Record: "id1", Field: "password"}, Label: "r"}
	valid, _ := secrets.SealClient(binding, []byte("clear"), []secrets.ClientHPKEPublic{identity.Public()}, signer)
	tampered := valid
	tampered.Ciphertext = append([]byte(nil), valid.Ciphertext...)
	tampered.Ciphertext[0] ^= 0x80
	badSigner, _ := secrets.SealClient(binding, []byte("clear"), []secrets.ClientHPKEPublic{identity.Public()}, otherSigner)
	movedTo := func(change func(*secrets.ClientBinding)) secrets.ClientSealed {
		b := binding
		change(&b)
		sealed, err := secrets.SealClient(b, []byte("clear"), []secrets.ClientHPKEPublic{identity.Public()}, signer)
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	openFlags := " --identity " + identityPath + " --tenant tenant-a --writers " + writersPath
	tests := []struct{ name, item, flags, want string }{
		{"swapped id", `{"id":"other","field":"password","value":"x"}`, "", "unexpected item"},
		{"swapped name", `{"id":"id1","field":"password","value":"x"}`, "", "mismatched id"},
		{"swapped field", `{"id":"id1","field":"other","value":"x"}`, "", "unexpected item"},
		{"missing item", "", "", "item count"},
		{"plain instead of sealed", `{"id":"id1","field":"password","value":"plain"}`, openFlags, "plain secret"},
		{"tenant mismatch", sealedItem("tenant-b", "id1", "password", valid), openFlags, "belongs to tenant"},
		{"tenant of the server not expected", sealedItem("tenant-a", "id1", "password", valid), " --identity " + identityPath + " --writers " + writersPath, "belongs to tenant"},
		{"untrusted writer", sealedItem("tenant-a", "id1", "password", badSigner), openFlags, "untrusted writer"},
		{"altered ciphertext", sealedItem("tenant-a", "id1", "password", tampered), openFlags, "altered or moved"},
		{"value of another record", sealedItem("tenant-a", "id1", "password", movedTo(func(b *secrets.ClientBinding) { b.Record = "id2" })), openFlags, "altered or moved"},
		{"value of another name", sealedItem("tenant-a", "id1", "password", movedTo(func(b *secrets.ClientBinding) { b.Label = "other" })), openFlags, "altered or moved"},
		{"value of another field", sealedItem("tenant-a", "id1", "password", movedTo(func(b *secrets.ClientBinding) { b.Field = "other" })), openFlags, "altered or moved"},
		{"value of another entity", sealedItem("tenant-a", "id1", "password", movedTo(func(b *secrets.ClientBinding) { b.Entity = "other" })), openFlags, "altered or moved"},
		{"sealed without identity", sealedItem("tenant-a", "id1", "password", valid), "", "--identity and --writers"},
	}
	oldTransport, oldExec := secretTransport, secretExec
	t.Cleanup(func() { secretTransport, secretExec = oldTransport, oldExec })
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			secretExec = func(string, []string, []string) error { called = true; return nil }
			secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/query") && tc.name == "swapped name" {
					return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"other"}}]}`), nil
				}
				if strings.HasSuffix(r.URL.Path, "/query") {
					return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
				}
				if strings.HasSuffix(r.URL.Path, "/reveal") {
					return secretResponse(200, `{"items":[`+tc.item+`]}`), nil
				}
				return secretResponse(500, ""), nil
			})
			args := []string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "A=r"}
			if tc.flags != "" {
				args = append(args, strings.Fields(tc.flags)...)
			}
			args = append(args, "--", "true")
			_, err := runSecrets(args, "")
			if err == nil || called || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("called=%v err=%v", called, err)
			}
		})
	}
}

func TestSecretsExecTriesEveryIdentityKey(t *testing.T) {
	wrong, _ := secrets.GenerateClientHPKESecret()
	identity, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	identityPath := filepath.Join(t.TempDir(), "identity")
	writersPath := filepath.Join(t.TempDir(), "writers")
	_ = os.WriteFile(identityPath, []byte(wrong.Encode()+"\n"+identity.Encode()+"\n"), 0600)
	_ = os.WriteFile(writersPath, []byte(signer.Public().Encode()+"\n"), 0600)
	binding := secrets.ClientBinding{Binding: secrets.Binding{Tenant: "tenant-a", Entity: "things", Record: "id1", Field: "password"}, Label: "r"}
	sealed, _ := secrets.SealClient(binding, []byte("opened"), []secrets.ClientHPKEPublic{identity.Public()}, signer)
	oldTransport, oldExec := secretTransport, secretExec
	t.Cleanup(func() { secretTransport, secretExec = oldTransport, oldExec })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		b, _ := json.Marshal(sealed)
		return secretResponse(200, `{"items":[{"id":"id1","field":"password","tenant":"tenant-a","sealed":`+string(b)+`}]}`), nil
	})
	called := false
	secretExec = func(_ string, _ []string, env []string) error {
		called = true
		if envValue(env, "A") != "opened" {
			t.Fatalf("env value %q", envValue(env, "A"))
		}
		return errors.New("sentinel")
	}
	_, err := runSecrets([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "A=r", "--tenant", "tenant-a", "--identity", identityPath, "--writers", writersPath, "--", "true"}, "")
	if !called || err == nil || err.Error() != "sentinel" {
		t.Fatalf("called=%v err=%v", called, err)
	}
}

func sealedItem(tenant, id, field string, sealed secrets.ClientSealed) string {
	b, _ := json.Marshal(sealed)
	return `{"id":"` + id + `","field":"` + field + `","tenant":"` + tenant + `","sealed":` + string(b) + `}`
}

func TestSecretsExecValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no env", []string{"--", "true"}, "--env"},
		{"bad variable", []string{"--env", "9BAD=r", "--", "true"}, "variable"},
		{"duplicate variable", []string{"--env", "X=a", "--env", "X=b", "--", "true"}, "repeated"},
		{"empty record", []string{"--env", "X=", "--", "true"}, "non-empty"},
		{"token variable", []string{"--env", "ENTITYBASE_TOKEN=a", "--", "true"}, "ENTITYBASE_TOKEN"},
		{"no command", []string{"--env", "X=a"}, "requires"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"secrets", "exec", "--entity", "things", "--field", "password"}, tc.args...)
			out, err := runSecrets(args, "")
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("output %q, err %v", out, err)
			}
		})
	}
}

func TestSecretsExecSetsEnvironmentAndDoesNotRunOnFailure(t *testing.T) {
	oldTransport, oldExec := secretTransport, secretExec
	t.Cleanup(func() { secretTransport, secretExec = oldTransport, oldExec })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			b, _ := io.ReadAll(r.Body)
			if bytes.Contains(b, []byte(`"value":"missing"`)) {
				return secretResponse(200, `{"items":[]}`), nil
			}
			return secretResponse(200, `{"items":[{"id":"id1","revision":3,"data":{"name":"same"}}]}`), nil
		}
		return secretResponse(200, `{"items":[{"id":"id1","field":"password","value":"secret-value"}]}`), nil
	})
	called := false
	secretExec = func(path string, argv, env []string) error {
		called = true
		if path == "" || argv[0] != "true" {
			t.Fatalf("exec args %q", argv)
		}
		if !reflect.DeepEqual(envValue(env, "A"), "secret-value") {
			t.Fatalf("env %v", env)
		}
		if envValue(env, "ENTITYBASE_TOKEN") != "" {
			t.Fatal("token environment retained")
		}
		return errors.New("test sentinel")
	}
	_, err := runSecrets([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "A=same", "--env", "B=same", "--", "true"}, "")
	if err == nil || !called {
		t.Fatalf("called %v err %v", called, err)
	}
	called = false
	_, err = runSecrets([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "A=missing", "--", "true"}, "")
	if err == nil || called || !strings.Contains(err.Error(), `"missing" was not found`) {
		t.Fatalf("missing secret called exec=%v err=%v", called, err)
	}
	called = false
	_, err = runSecrets([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "A=same", "--", "entitybase-command-does-not-exist"}, "")
	if err == nil || called {
		t.Fatalf("missing command called exec=%v err=%v", called, err)
	}
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if ok && k == key {
			return v
		}
	}
	return ""
}

func TestSecretsErrorsDoNotPrintSecretValue(t *testing.T) {
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(*http.Request) (*http.Response, error) {
		return secretResponse(500, `{"title":"private-value"}`), nil
	})
	out, err := runSecrets([]string{"secrets", "set", "r", "--entity", "things", "--field", "password"}, "private-value")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(out+err.Error(), "private-value") {
		t.Fatalf("secret leaked: %q %v", out, err)
	}
}

func TestSecretsExecNULNamesVariable(t *testing.T) {
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":3,"data":{"name":"r"}}]}`), nil
		}
		return secretResponse(200, `{"items":[{"id":"id1","field":"password","value":"bad\u0000value"}]}`), nil
	})
	oldExec := secretExec
	secretExec = func(string, []string, []string) error { t.Fatal("exec called"); return nil }
	t.Cleanup(func() { secretExec = oldExec })
	_, err := runSecrets([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "MY_SECRET=r", "--", "true"}, "")
	if err == nil || !strings.Contains(err.Error(), "MY_SECRET") {
		t.Fatalf("err %v", err)
	}
}

func TestSecretsExecProcessExitCode(t *testing.T) {
	if os.Getenv("ENTITYBASE_SECRET_EXEC_HELPER") == "1" {
		secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/query") {
				return secretResponse(200, `{"items":[{"id":"id1","revision":3,"data":{"name":"r"}}]}`), nil
			}
			return secretResponse(200, `{"items":[{"id":"id1","field":"password","value":"secret"}]}`), nil
		})
		cmd := root()
		cmd.SetArgs([]string{"secrets", "exec", "--entity", "things", "--field", "password", "--env", "PASS=r", "/bin/sh", "-c", "exit 7"})
		if err := cmd.Execute(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSecretsExecProcessExitCode$")
	cmd.Env = append(os.Environ(), "ENTITYBASE_SECRET_EXEC_HELPER=1")
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("child error = %v", err)
	}
}

func TestSecretsRecipientsAddAndRemoveReaders(t *testing.T) {
	reader, _ := secrets.GenerateClientHPKESecret()
	added, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	binding := clientBinding("tenant-a", "things", "id1", "password", "r")
	initial, _ := secrets.SealClient(binding, []byte("opened"), []secrets.ClientHPKEPublic{reader.Public()}, signer)
	identityPath, writersPath := writeClientTestFiles(t, reader.Encode()+"\n", signer.Public().Encode()+"\n")
	recipientsPath := filepath.Join(t.TempDir(), "recipients")
	_ = os.WriteFile(recipientsPath, []byte(reader.Public().Encode()+"\n"+added.Public().Encode()+"\n"), 0600)
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	var saved secrets.ClientSealed
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":4,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"client","recovery":"`+reader.Public().Fingerprint()+`"}]}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/reveal") {
			return secretResponse(200, `{"items":[`+sealedItem("tenant-a", "id1", "password", initial)+`]}`), nil
		}
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			var v struct {
				Sealed secrets.ClientSealed `json:"sealed"`
			}
			_ = json.Unmarshal(b, &v)
			saved = v.Sealed
			return secretResponse(204, ""), nil
		}
		return secretResponse(500, ""), nil
	})
	_, err := runSecrets([]string{"secrets", "recipients", "r", "--entity", "things", "--field", "password", "--tenant", "tenant-a", "--identity", identityPath, "--writers", writersPath, "--recipients", recipientsPath}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []secrets.ClientHPKESecret{reader, added} {
		if got, e := secrets.OpenClient(binding, saved, id, []secrets.ClientSigningPublic{signer.Public()}); e != nil || string(got) != "opened" {
			t.Fatalf("added reader open: %q, %v", got, e)
		}
	}
	recipientsPath = filepath.Join(t.TempDir(), "recipients2")
	_ = os.WriteFile(recipientsPath, []byte(added.Public().Encode()+"\n"), 0600)
	identityPath, writersPath = writeClientTestFiles(t, added.Encode()+"\n", signer.Public().Encode()+"\n")
	oldSealed := saved
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":5,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"client","recovery":"`+added.Public().Fingerprint()+`"}]}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/reveal") {
			return secretResponse(200, `{"items":[`+sealedItem("tenant-a", "id1", "password", oldSealed)+`]}`), nil
		}
		if r.Method == http.MethodPut {
			b, _ := io.ReadAll(r.Body)
			var v struct {
				Sealed secrets.ClientSealed `json:"sealed"`
			}
			_ = json.Unmarshal(b, &v)
			saved = v.Sealed
			return secretResponse(204, ""), nil
		}
		return secretResponse(500, ""), nil
	})
	_, err = runSecrets([]string{"secrets", "recipients", "r", "--entity", "things", "--field", "password", "--tenant", "tenant-a", "--identity", identityPath, "--writers", writersPath, "--recipients", recipientsPath, "--sign-key", filepath.Join(t.TempDir(), "sign")}, "")
	if err == nil || !strings.Contains(err.Error(), "--sign-key") {
		t.Fatalf("missing sign key err=%v", err)
	}
	signPath := filepath.Join(t.TempDir(), "sign")
	_ = os.WriteFile(signPath, []byte(signer.Encode()+"\n"), 0600)
	_, err = runSecrets([]string{"secrets", "recipients", "r", "--entity", "things", "--field", "password", "--tenant", "tenant-a", "--identity", identityPath, "--writers", writersPath, "--recipients", recipientsPath, "--sign-key", signPath}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, e := secrets.OpenClient(binding, saved, reader, []secrets.ClientSigningPublic{signer.Public()}); !errors.Is(e, secrets.ErrNoIdentityKey) {
		t.Fatalf("removed reader still opens: %v", e)
	}
}

func writeClientTestFiles(t *testing.T, identity, writers string) (string, string) {
	t.Helper()
	idPath, writersPath := filepath.Join(t.TempDir(), "identity"), filepath.Join(t.TempDir(), "writers")
	if err := os.WriteFile(idPath, []byte(identity), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(writersPath, []byte(writers), 0600); err != nil {
		t.Fatal(err)
	}
	return idPath, writersPath
}

func TestSecretsRecoverTestRequiresRecoveryIdentity(t *testing.T) {
	reader, _ := secrets.GenerateClientHPKESecret()
	recovery, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	binding := clientBinding("tenant-a", "things", "id1", "password", "r")
	sealed, _ := secrets.SealClient(binding, []byte("opened"), []secrets.ClientHPKEPublic{reader.Public(), recovery.Public()}, signer)
	idPath, writersPath := writeClientTestFiles(t, reader.Encode()+"\n", signer.Public().Encode()+"\n")
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"client","recovery":"`+recovery.Public().Fingerprint()+`"}]}`), nil
		}
		return secretResponse(200, `{"items":[`+sealedItem("tenant-a", "id1", "password", sealed)+`]}`), nil
	})
	out, err := runSecrets([]string{"secrets", "recover-test", "r", "--entity", "things", "--field", "password", "--tenant", "tenant-a", "--identity", idPath, "--writers", writersPath}, "")
	if err == nil || !strings.Contains(err.Error(), recovery.Public().Fingerprint()) || strings.Contains(out, "opened") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestSecretsSealMidBatch412ReportsCompletedNames(t *testing.T) {
	recovery, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	recipientsPath, signPath := filepath.Join(t.TempDir(), "recipients"), filepath.Join(t.TempDir(), "sign")
	_ = os.WriteFile(recipientsPath, []byte(recovery.Public().Encode()+"\n"), 0600)
	_ = os.WriteFile(signPath, []byte(signer.Encode()+"\n"), 0600)
	sets := 0
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			b, _ := io.ReadAll(r.Body)
			name := "a"
			if bytes.Contains(b, []byte(`"b"`)) {
				name = "b"
			}
			id := "id" + name
			return secretResponse(200, `{"items":[{"id":"`+id+`","revision":2,"data":{"name":"`+name+`"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"server","recovery":"`+recovery.Public().Fingerprint()+`"}]}`), nil
		}
		if strings.HasSuffix(r.URL.Path, "/reveal") {
			return secretResponse(200, `{"items":[{"id":"ida","field":"password","value":"secret-a"},{"id":"idb","field":"password","value":"secret-b"}]}`), nil
		}
		sets++
		if sets == 2 {
			return secretResponse(412, `{"title":"stale"}`), nil
		}
		return secretResponse(204, ""), nil
	})
	_, err := runSecrets([]string{"secrets", "seal", "a", "b", "--entity", "things", "--field", "password", "--recipients", recipientsPath, "--sign-key", signPath}, "")
	if err == nil || !strings.Contains(err.Error(), "1 of 2 done") {
		t.Fatalf("err=%v", err)
	}
}

func TestSecretsSealRejectsSealedValueAndMissingRecovery(t *testing.T) {
	recovery, _ := secrets.GenerateClientHPKESecret()
	signer, _ := secrets.GenerateClientSigningSecret()
	recipientsPath, signPath := filepath.Join(t.TempDir(), "recipients"), filepath.Join(t.TempDir(), "sign")
	_ = os.WriteFile(recipientsPath, []byte(recovery.Public().Encode()+"\n"), 0600)
	_ = os.WriteFile(signPath, []byte(signer.Encode()+"\n"), 0600)
	old := secretTransport
	t.Cleanup(func() { secretTransport = old })
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		if r.Method == http.MethodGet {
			return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"server","recovery":"`+recovery.Public().Fingerprint()+`"}]}`), nil
		}
		return secretResponse(200, `{"items":[{"id":"id1","field":"password","sealed":{}}]}`), nil
	})
	_, err := runSecrets([]string{"secrets", "seal", "r", "--entity", "things", "--field", "password", "--recipients", recipientsPath, "--sign-key", signPath}, "")
	if err == nil || !strings.Contains(err.Error(), "sealed secret requires") {
		t.Fatalf("sealed reveal err=%v", err)
	}
	secretTransport = secretRoundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":1,"data":{"name":"r"}}]}`), nil
		}
		return secretResponse(200, `{"items":[{"field":"password","mode":"client","stored_mode":"server","recovery":"absent"}]}`), nil
	})
	_, err = runSecrets([]string{"secrets", "seal", "r", "--entity", "things", "--field", "password", "--recipients", recipientsPath, "--sign-key", signPath}, "")
	if err == nil || !strings.Contains(err.Error(), "recovery key fingerprint absent") {
		t.Fatalf("missing recovery err=%v", err)
	}
}
