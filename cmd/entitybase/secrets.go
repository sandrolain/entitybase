package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/secretsclient"
)

const maxSecretInput = 64 << 10

var (
	// Tests replace these two.
	secretExec      = syscall.Exec
	secretTransport http.RoundTripper

	secretVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func secretsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "secrets", Short: "Manage secret fields", Args: cobra.NoArgs}
	cmd.AddCommand(secretsKeygenCommand(), secretsRewrapCommand(), secretsSetCommand(), secretsExecCommand(), secretsPublicKeyCommand(), secretsRecipientsCommand(), secretsSealCommand(), secretsRecoverTestCommand())
	return cmd
}

func secretsKeygenCommand() *cobra.Command {
	var clientKey, signKey bool
	cmd := &cobra.Command{
		Use: "keygen <file>", Short: "Create a server key file", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if clientKey && signKey {
				return errors.New("choose either --client or --sign")
			}
			if clientKey || signKey {
				return writeClientKey(cmd, args[0], signKey)
			}
			f, err := os.OpenFile(args[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return fmt.Errorf("create key file: %w", err)
			}
			ok := false
			defer func() {
				if !ok {
					_ = os.Remove(args[0])
				}
			}()
			if _, err := io.WriteString(f, secrets.GenerateKey()+"\n"); err != nil {
				_ = f.Close()
				return fmt.Errorf("write key file: %w", err)
			}
			if err := f.Close(); err != nil {
				return fmt.Errorf("close key file: %w", err)
			}
			ok = true
			_, err = fmt.Fprintln(cmd.OutOrStdout(), args[0])
			return err
		},
	}
	cmd.Flags().BoolVar(&clientKey, "client", false, "create a client identity key")
	cmd.Flags().BoolVar(&signKey, "sign", false, "create a signing key")
	return cmd
}

type secretFlags struct {
	server, entity, field, nameField string
	connection                       connectionFlags
}

func bindSecretFlags(cmd *cobra.Command, f *secretFlags) {
	cmd.Flags().StringVar(&f.server, "server", "http://127.0.0.1:8080", "server URL")
	cmd.Flags().StringVar(&f.entity, "entity", "", "entity name")
	cmd.Flags().StringVar(&f.field, "field", "", "secret field name")
	cmd.Flags().StringVar(&f.nameField, "name-field", "name", "record name field")
	bindConnectionFlags(cmd, &f.connection)
	_ = cmd.MarkFlagRequired("entity")
	_ = cmd.MarkFlagRequired("field")
}

func bindConnectionFlags(cmd *cobra.Command, f *connectionFlags) {
	cmd.Flags().StringVar(&f.tokenURL, "token-url", "", "OAuth token URL")
	cmd.Flags().StringVar(&f.clientID, "client-id", "", "OAuth client ID")
	cmd.Flags().StringVar(&f.secretFile, "client-secret-file", "", "file containing OAuth client secret")
	cmd.Flags().StringVar(&f.audience, "audience", "", "OAuth audience")
	cmd.Flags().StringVar(&f.scope, "scope", "", "OAuth scope")
}

type connectionFlags struct{ tokenURL, clientID, secretFile, audience, scope string }

func (f connectionFlags) tokenSource(cmd *cobra.Command) (secretsclient.TokenSource, error) {
	if f.tokenURL == "" {
		for _, name := range []string{"client-id", "client-secret-file", "audience", "scope"} {
			if cmd.Flags().Changed(name) {
				return nil, fmt.Errorf("--%s requires --token-url", name)
			}
		}
		return secretsclient.StaticToken(os.Getenv("ENTITYBASE_TOKEN")), nil
	}
	if f.clientID == "" || f.secretFile == "" {
		return nil, errors.New("--token-url requires --client-id and --client-secret-file")
	}
	data, err := os.ReadFile(f.secretFile)
	if err != nil {
		return nil, fmt.Errorf("--client-secret-file: %w", err)
	}
	secret, newline := strings.CutSuffix(string(data), "\n")
	if newline {
		secret = strings.TrimSuffix(secret, "\r")
	}
	token, err := secretsclient.ClientCredentials(secretsclient.Credentials{TokenURL: f.tokenURL, ClientID: f.clientID, ClientSecret: secret, Audience: f.audience, Scope: f.scope}, secretTransport)
	if err != nil {
		return nil, fmt.Errorf("--token-url: %w", err)
	}
	return token, nil
}

func (f secretFlags) client(cmd *cobra.Command) (*secretsclient.Client, error) {
	token, err := f.connection.tokenSource(cmd)
	if err != nil {
		return nil, err
	}
	client, err := secretsclient.New(f.server, token, secretTransport)
	if err != nil {
		return nil, fmt.Errorf("--server: %w", err)
	}
	return client, nil
}

func secretsSetCommand() *cobra.Command {
	f := secretFlags{}
	var keepNewline bool
	var recipientsFile, signKeyFile, tenant string
	cmd := &cobra.Command{Use: "set <name>", Short: "Set a secret field", Args: cobra.ExactArgs(1)}
	bindSecretFlags(cmd, &f)
	cmd.Flags().BoolVar(&keepNewline, "keep-newline", false, "keep a final newline in the value")
	cmd.Flags().StringVar(&recipientsFile, "recipients", "", "file containing recipient public keys")
	cmd.Flags().StringVar(&signKeyFile, "sign-key", "", "file containing signing secret")
	cmd.Flags().StringVar(&tenant, "tenant", "", "tenant of the record, for entities divided by tenant")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxSecretInput+1))
		if err != nil {
			return fmt.Errorf("read secret value: %w", err)
		}
		if len(data) > maxSecretInput {
			return errors.New("secret value exceeds 64 KiB")
		}
		if !keepNewline {
			if len(data) > 0 && data[len(data)-1] == '\n' {
				data = data[:len(data)-1]
				if len(data) > 0 && data[len(data)-1] == '\r' {
					data = data[:len(data)-1]
				}
			}
		}
		if len(data) == 0 {
			return errors.New("secret value is empty")
		}
		if !utf8.Valid(data) {
			return errors.New("secret value is not valid UTF-8")
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		record, err := client.FieldForName(ctx, f.entity, f.nameField, args[0], f.field)
		if err != nil {
			return redactSecretError(err, data)
		}
		if record.Info.Mode == "client" {
			if recipientsFile == "" || signKeyFile == "" {
				return errors.New("client field requires --recipients and --sign-key")
			}
			if err := checkTenant(args[0], record.Tenant, tenant); err != nil {
				return err
			}
			recipients, signer, err := clientKeyFiles(recipientsFile, signKeyFile)
			if err != nil {
				return err
			}
			found := false
			for _, recipient := range recipients {
				if recipient.Fingerprint() == record.Info.Recovery {
					found = true
				}
			}
			if !found {
				return errors.New("recovery key fingerprint is missing from --recipients")
			}
			sealed, err := clientSeal(data, clientBinding(tenant, f.entity, record.ID, f.field, args[0]), recipients, signer)
			if err != nil {
				return err
			}
			return redactSecretError(client.SetSealed(ctx, f.entity, f.field, record, sealed), data)
		}
		if recipientsFile != "" || signKeyFile != "" {
			return errors.New("--recipients and --sign-key require a client field")
		}
		if err := client.SetRecord(ctx, f.entity, f.field, record, string(data)); err != nil {
			return redactSecretError(err, data)
		}
		return nil
	}
	return cmd
}

func redactSecretError(err error, secret []byte) error {
	if err != nil && len(secret) != 0 && strings.Contains(err.Error(), string(secret)) {
		return errors.New("set secret failed; the answer is hidden because it contains the value")
	}
	return err
}

func secretsExecCommand() *cobra.Command {
	f := secretFlags{}
	var envs []string
	var identityFile, writersFile, tenant string
	cmd := &cobra.Command{DisableFlagsInUseLine: true, Use: "exec [flags] --env VARIABLE=name -- command [args...]", Short: "Run a command with secret fields in its environment", Args: cobra.MinimumNArgs(1)}
	bindSecretFlags(cmd, &f)
	// Flags after the command belong to it, also without "--".
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringArrayVar(&envs, "env", nil, "set VARIABLE from a record name (repeatable)")
	cmd.Flags().StringVar(&identityFile, "identity", "", "client identity key file")
	cmd.Flags().StringVar(&writersFile, "writers", "", "trusted writer public keys")
	cmd.Flags().StringVar(&tenant, "tenant", "", "tenant of the record, for entities divided by tenant")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if len(envs) == 0 {
			return errors.New("at least one --env is required")
		}
		seen := map[string]bool{}
		names := make([]string, 0, len(envs))
		vars := make([]string, 0, len(envs))
		for _, item := range envs {
			variable, name, ok := strings.Cut(item, "=")
			if !ok || name == "" {
				return errors.New("--env must be VARIABLE=name with a non-empty name")
			}
			if !secretVariable.MatchString(variable) {
				return errors.New("--env has an invalid variable name")
			}
			if variable == "ENTITYBASE_TOKEN" {
				return errors.New("ENTITYBASE_TOKEN cannot be set by --env")
			}
			if seen[variable] {
				return errors.New("--env variable is repeated")
			}
			seen[variable] = true
			vars = append(vars, variable)
			names = append(names, name)
		}
		path, err := exec.LookPath(args[0])
		if err != nil {
			return fmt.Errorf("find command: %w", err)
		}
		var identities []secrets.ClientHPKESecret
		var writers []secrets.ClientSigningPublic
		if identityFile != "" {
			if writersFile == "" {
				return errors.New("sealed secrets require --identity and --writers")
			}
			identities, writers, err = loadClientOpenKeys(identityFile, writersFile)
			if err != nil {
				return err
			}
		} else if writersFile != "" {
			return errors.New("--writers requires --identity")
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		uniqueNames := make([]string, 0, len(names))
		nameSeen := make(map[string]bool, len(names))
		for _, name := range names {
			if !nameSeen[name] {
				nameSeen[name] = true
				uniqueNames = append(uniqueNames, name)
			}
		}
		var values map[string]string
		if identityFile != "" {
			sealedValues, err := client.RevealSealed(ctx, f.entity, f.field, f.nameField, uniqueNames)
			if err != nil {
				return err
			}
			values = make(map[string]string, len(sealedValues))
			for name, item := range sealedValues {
				if err := checkTenant(name, item.Tenant, tenant); err != nil {
					return err
				}
				plain, err := clientOpen(item.Sealed, clientBinding(item.Tenant, f.entity, item.ID, f.field, name), identities, writers)
				if err != nil {
					return err
				}
				values[name] = string(plain)
			}
		} else {
			values, err = client.Reveal(ctx, f.entity, f.field, f.nameField, uniqueNames)
			if err == nil && values == nil {
				return errors.New("sealed secret requires --identity and --writers")
			}
		}
		if err != nil {
			return err
		}
		bindings := make([]string, len(vars))
		for i, variable := range vars {
			value, ok := values[names[i]]
			if !ok {
				return fmt.Errorf("secret for %s was not returned", variable)
			}
			if strings.IndexByte(value, 0) >= 0 {
				return fmt.Errorf("secret for %s contains a NUL byte", variable)
			}
			bindings[i] = variable + "=" + value
		}
		childEnv := make([]string, 0, len(os.Environ())+len(bindings))
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if key != "ENTITYBASE_TOKEN" && !seen[key] {
				childEnv = append(childEnv, entry)
			}
		}
		childEnv = append(childEnv, bindings...)
		return secretExec(path, args, childEnv)
	}
	return cmd
}
