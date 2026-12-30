package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
		data, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/query") {
			return secretResponse(200, `{"items":[{"id":"id1","revision":3,"data":{"name":"r"}}]}`), nil
		}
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
