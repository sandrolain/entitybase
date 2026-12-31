package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/secretsclient"
)

func writeClientKey(cmd *cobra.Command, path string, signing bool) error {
	var entry, public, fingerprint string
	if signing {
		key, err := secrets.GenerateClientSigningSecret()
		if err != nil {
			return errors.New("generate signing key failed")
		}
		entry, public, fingerprint = key.Encode(), key.Public().Encode(), key.Public().Fingerprint()
	} else {
		key, err := secrets.GenerateClientHPKESecret()
		if err != nil {
			return errors.New("generate client key failed")
		}
		entry, public, fingerprint = key.Encode(), key.Public().Encode(), key.Public().Fingerprint()
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create key file %s: %w", path, err)
	}
	if _, err = f.WriteString(entry + "\n"); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("write key file %s: %w", path, err)
	}
	if err = f.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close key file %s: %w", path, err)
	}
	if _, err = fmt.Fprintln(cmd.OutOrStdout(), public); err != nil {
		return err
	}
	_, err = fmt.Fprintln(cmd.OutOrStdout(), fingerprint)
	return err
}

func secretsPublicKeyCommand() *cobra.Command {
	return &cobra.Command{Use: "public-key <file>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		keys, err := secrets.LoadClientKeys(args[0])
		if err != nil {
			return fmt.Errorf("load client key file %s: %w", args[0], err)
		}
		for _, key := range keys.HPKESecrets {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), key.Public().Encode()+"\n"+key.Public().Fingerprint())
			if err != nil {
				return err
			}
		}
		for _, key := range keys.SigningSecrets {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), key.Public().Encode()+"\n"+key.Public().Fingerprint())
			if err != nil {
				return err
			}
		}
		if len(keys.HPKESecrets)+len(keys.SigningSecrets) > 0 {
			return nil
		}
		return errors.New("key file has no private client key")
	}}
}

func clientKeyFiles(recipientsPath, signPath string) ([]secrets.ClientHPKEPublic, secrets.ClientSigningSecret, error) {
	recipients, err := secrets.LoadClientKeys(recipientsPath)
	if err != nil {
		return nil, secrets.ClientSigningSecret{}, fmt.Errorf("load --recipients %s: %w", recipientsPath, err)
	}
	if len(recipients.HPKEPublics) == 0 {
		return nil, secrets.ClientSigningSecret{}, errors.New("recipients file must contain HPKE public keys")
	}
	signers, err := secrets.LoadClientKeys(signPath)
	if err != nil {
		return nil, secrets.ClientSigningSecret{}, fmt.Errorf("load --sign-key %s: %w", signPath, err)
	}
	if len(signers.SigningSecrets) == 0 {
		return nil, secrets.ClientSigningSecret{}, errors.New("sign key file must contain a signing secret")
	}
	return recipients.HPKEPublics, signers.SigningSecrets[0], nil
}

// checkTenant refuses the tenant told by the server unless the user expects it:
// a value of another tenant can carry the same entity, field and name.
func checkTenant(name, got, want string) error {
	if got != want {
		return fmt.Errorf("secret %q belongs to tenant %q, not to %q: check --tenant", name, got, want)
	}
	return nil
}

func clientBinding(tenant, entity, id, field, label string) secrets.ClientBinding {
	return secrets.ClientBinding{Binding: secrets.Binding{Tenant: tenant, Entity: entity, Record: id, Field: field}, Label: label}
}

func clientSeal(value []byte, binding secrets.ClientBinding, recipients []secrets.ClientHPKEPublic, signer secrets.ClientSigningSecret) ([]byte, error) {
	sealed, err := secrets.SealClient(binding, value, recipients, signer)
	if err != nil {
		return nil, errors.New("seal client secret failed")
	}
	return json.Marshal(sealed)
}

func loadClientOpenKeys(identityPath, writersPath string) ([]secrets.ClientHPKESecret, []secrets.ClientSigningPublic, error) {
	identity, err := secrets.LoadClientKeys(identityPath)
	if err != nil {
		return nil, nil, fmt.Errorf("load --identity %s: %w", identityPath, err)
	}
	if len(identity.HPKESecrets) == 0 {
		return nil, nil, fmt.Errorf("--identity %s must contain an HPKE secret", identityPath)
	}
	writers, err := secrets.LoadClientKeys(writersPath)
	if err != nil {
		return nil, nil, fmt.Errorf("load --writers %s: %w", writersPath, err)
	}
	if len(writers.SigningPublics) == 0 {
		return nil, nil, fmt.Errorf("--writers %s must contain signing public keys", writersPath)
	}
	return identity.HPKESecrets, writers.SigningPublics, nil
}

func clientOpen(raw json.RawMessage, binding secrets.ClientBinding, identities []secrets.ClientHPKESecret, writers []secrets.ClientSigningPublic) ([]byte, error) {
	return openClientNamed(binding.Label, raw, binding, identities, writers)
}

func openClientNamed(name string, raw json.RawMessage, binding secrets.ClientBinding, identities []secrets.ClientHPKESecret, writers []secrets.ClientSigningPublic) ([]byte, error) {
	sealed, err := secrets.ParseClientSealed(raw)
	if err != nil {
		return nil, fmt.Errorf("secret %q: altered or moved value", name)
	}
	var last error
	for _, identity := range identities {
		plain, openErr := secrets.OpenClient(binding, sealed, identity, writers)
		if openErr == nil {
			return plain, nil
		}
		// A key that is not a reader says less than any other failure.
		if last == nil || errors.Is(last, secrets.ErrNoIdentityKey) {
			last = openErr
		}
	}
	switch {
	case errors.Is(last, secrets.ErrNoIdentityKey):
		return nil, fmt.Errorf("secret %q: not a reader", name)
	case errors.Is(last, secrets.ErrUntrustedSigner):
		return nil, fmt.Errorf("secret %q: untrusted writer", name)
	default:
		return nil, fmt.Errorf("secret %q: altered or moved value", name)
	}
}

func secretsRecipientsCommand() *cobra.Command {
	f := secretFlags{}
	var identityFile, writersFile, recipientsFile, signKeyFile, tenant string
	cmd := &cobra.Command{Use: "recipients <name>", Short: "Replace readers of a client secret", Args: cobra.ExactArgs(1)}
	bindSecretFlags(cmd, &f)
	cmd.Flags().StringVar(&identityFile, "identity", "", "client identity key file")
	cmd.Flags().StringVar(&writersFile, "writers", "", "trusted writer public keys")
	cmd.Flags().StringVar(&recipientsFile, "recipients", "", "file containing recipient public keys")
	cmd.Flags().StringVar(&signKeyFile, "sign-key", "", "file containing signing secret")
	cmd.Flags().StringVar(&tenant, "tenant", "", "tenant of the record, for entities divided by tenant")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if identityFile == "" || writersFile == "" || recipientsFile == "" {
			return errors.New("recipients requires --identity, --writers and --recipients")
		}
		identities, writers, err := loadClientOpenKeys(identityFile, writersFile)
		if err != nil {
			return err
		}
		recipientKeys, err := secrets.LoadClientKeys(recipientsFile)
		if err != nil {
			return fmt.Errorf("load --recipients %s: %w", recipientsFile, err)
		}
		if len(recipientKeys.HPKEPublics) == 0 {
			return errors.New("recipients file must contain HPKE public keys")
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		record, err := client.FieldForName(ctx, f.entity, f.nameField, args[0], f.field)
		if err != nil {
			return err
		}
		if record.Info.Mode != "client" || record.Info.StoredMode != "client" {
			return errors.New("secret is not stored in client mode")
		}
		items, err := client.RevealSealed(ctx, f.entity, f.field, f.nameField, []string{args[0]})
		if err != nil {
			return err
		}
		item := items[args[0]]
		if item.ID != record.ID {
			return fmt.Errorf("secret %q: the record changed; try again", args[0])
		}
		if err := checkTenant(args[0], item.Tenant, tenant); err != nil {
			return err
		}
		binding := clientBinding(item.Tenant, f.entity, item.ID, f.field, args[0])
		plain, err := openClientNamed(args[0], item.Sealed, binding, identities, writers)
		if err != nil {
			return err
		}
		sealed, err := secrets.ParseClientSealed(item.Sealed)
		if err != nil {
			return fmt.Errorf("secret %q: altered or moved value", args[0])
		}
		desired := recipientKeys.HPKEPublics
		desiredIDs := map[string]bool{}
		for _, key := range desired {
			desiredIDs[key.Fingerprint()] = true
		}
		oldIDs := map[string]bool{}
		for _, r := range sealed.Recipients {
			oldIDs[r.ID] = true
		}
		var added, removed []string
		for id := range desiredIDs {
			if !oldIDs[id] {
				added = append(added, id)
			}
		}
		for id := range oldIDs {
			if !desiredIDs[id] {
				removed = append(removed, id)
			}
		}
		if len(added)+len(removed) == 0 {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "Readers are unchanged.")
			return err
		}
		if !desiredIDs[record.Info.Recovery] {
			return fmt.Errorf("recovery key fingerprint %s is missing from --recipients", record.Info.Recovery)
		}
		var updated secrets.ClientSealed
		if len(removed) == 0 {
			identity, ok := matchingIdentity(identities, sealed.Recipients)
			if !ok {
				return fmt.Errorf("secret %q: not a reader", args[0])
			}
			updated, err = secrets.RewrapClient(binding, sealed, identity, writers, desired)
		} else {
			if signKeyFile == "" {
				return errors.New("removing a reader needs --sign-key and a new data key")
			}
			_, signer, loadErr := clientKeyFiles(recipientsFile, signKeyFile)
			if loadErr != nil {
				return loadErr
			}
			updated, err = secrets.SealClient(binding, plain, desired, signer)
		}
		if err != nil {
			return fmt.Errorf("secret %q: could not update readers", args[0])
		}
		raw, err := json.Marshal(updated)
		if err != nil {
			return errors.New("encode updated sealed secret failed")
		}
		if err = client.SetSealed(ctx, f.entity, f.field, record, raw); err != nil {
			return fmt.Errorf("update secret %q: %w", args[0], err)
		}
		for _, id := range added {
			if _, err = fmt.Fprintln(cmd.OutOrStdout(), "added", id); err != nil {
				return err
			}
		}
		for _, id := range removed {
			if _, err = fmt.Fprintln(cmd.OutOrStdout(), "removed", id); err != nil {
				return err
			}
		}
		if len(removed) > 0 {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "A removed reader may have kept the value; change it.")
		}
		return err
	}
	return cmd
}

func matchingIdentity(identities []secrets.ClientHPKESecret, recipients []secrets.ClientRecipient) (secrets.ClientHPKESecret, bool) {
	for _, identity := range identities {
		for _, recipient := range recipients {
			if identity.Public().Fingerprint() == recipient.ID {
				return identity, true
			}
		}
	}
	return secrets.ClientHPKESecret{}, false
}

func secretsSealCommand() *cobra.Command {
	f := secretFlags{}
	var recipientsFile, signKeyFile, tenant string
	cmd := &cobra.Command{Use: "seal <name>...", Short: "Seal client mode secrets", Args: cobra.MinimumNArgs(1)}
	bindSecretFlags(cmd, &f)
	cmd.Flags().StringVar(&recipientsFile, "recipients", "", "file containing recipient public keys")
	cmd.Flags().StringVar(&signKeyFile, "sign-key", "", "file containing signing secret")
	cmd.Flags().StringVar(&tenant, "tenant", "", "tenant of the record, for entities divided by tenant")
	cmd.RunE = func(cmd *cobra.Command, names []string) error {
		if recipientsFile == "" || signKeyFile == "" {
			return errors.New("seal requires --recipients and --sign-key")
		}
		recipients, signer, err := clientKeyFiles(recipientsFile, signKeyFile)
		if err != nil {
			return err
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		type pending struct {
			name   string
			record secretsclient.FieldRecord
		}
		var todo []pending
		var skipped []string
		seen := map[string]bool{}
		for _, name := range names {
			if seen[name] {
				continue
			}
			seen[name] = true
			record, lookupErr := client.FieldForName(ctx, f.entity, f.nameField, name, f.field)
			if lookupErr != nil {
				return lookupErr
			}
			if record.Info.Mode != "client" {
				return fmt.Errorf("secret %q is not in client mode", name)
			}
			if err := checkTenant(name, record.Tenant, tenant); err != nil {
				return err
			}
			if record.Info.StoredMode == "client" {
				skipped = append(skipped, name)
				continue
			}
			if record.Info.StoredMode != "server" {
				return fmt.Errorf("secret %q has no value", name)
			}
			found := false
			for _, key := range recipients {
				if key.Fingerprint() == record.Info.Recovery {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("secret %q: recovery key fingerprint %s is missing from --recipients", name, record.Info.Recovery)
			}
			todo = append(todo, pending{name, record})
		}
		for _, name := range skipped {
			if _, err = fmt.Fprintf(cmd.OutOrStdout(), "already sealed: %s\n", name); err != nil {
				return err
			}
		}
		if len(todo) == 0 {
			return nil
		}
		pendingNames := make([]string, len(todo))
		for i, item := range todo {
			pendingNames[i] = item.name
		}
		values, err := client.Reveal(ctx, f.entity, f.field, f.nameField, pendingNames)
		if err != nil {
			return err
		}
		done := 0
		for _, item := range todo {
			sealed, sealErr := clientSeal([]byte(values[item.name]), clientBinding(tenant, f.entity, item.record.ID, f.field, item.name), recipients, signer)
			if sealErr != nil {
				return fmt.Errorf("seal %q: %w", item.name, sealErr)
			}
			if sealErr = client.SetSealed(ctx, f.entity, f.field, item.record, sealed); sealErr != nil {
				return fmt.Errorf("seal %q (%d of %d done): %w", item.name, done, len(todo), sealErr)
			}
			done++
			if _, err = fmt.Fprintf(cmd.OutOrStdout(), "sealed: %s\n", item.name); err != nil {
				return err
			}
		}
		if _, err = fmt.Fprintln(cmd.OutOrStdout(), "Old copies stay in backups; change the external tokens."); err != nil {
			return err
		}
		return nil
	}
	return cmd
}

func secretsRecoverTestCommand() *cobra.Command {
	f := secretFlags{}
	var identityFile, writersFile, tenant string
	cmd := &cobra.Command{Use: "recover-test <name>", Short: "Test the client recovery key", Args: cobra.ExactArgs(1)}
	bindSecretFlags(cmd, &f)
	cmd.Flags().StringVar(&identityFile, "identity", "", "client identity key file")
	cmd.Flags().StringVar(&writersFile, "writers", "", "trusted writer public keys")
	cmd.Flags().StringVar(&tenant, "tenant", "", "tenant of the record, for entities divided by tenant")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if identityFile == "" || writersFile == "" {
			return errors.New("recover-test requires --identity and --writers")
		}
		identities, writers, err := loadClientOpenKeys(identityFile, writersFile)
		if err != nil {
			return err
		}
		client, err := f.client(cmd)
		if err != nil {
			return err
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		record, err := client.FieldForName(ctx, f.entity, f.nameField, args[0], f.field)
		if err != nil {
			return err
		}
		items, err := client.RevealSealed(ctx, f.entity, f.field, f.nameField, []string{args[0]})
		if err != nil {
			return err
		}
		item := items[args[0]]
		if item.ID != record.ID {
			return fmt.Errorf("secret %q: the record changed; try again", args[0])
		}
		if err := checkTenant(args[0], item.Tenant, tenant); err != nil {
			return err
		}
		if _, err := secrets.ParseClientSealed(item.Sealed); err != nil {
			return fmt.Errorf("secret %q: altered or moved value", args[0])
		}
		var recoveryIdentity []secrets.ClientHPKESecret
		for _, identity := range identities {
			if identity.Public().Fingerprint() == record.Info.Recovery {
				recoveryIdentity = append(recoveryIdentity, identity)
			}
		}
		if len(recoveryIdentity) == 0 {
			return fmt.Errorf("recovery key fingerprint %s is missing from --identity", record.Info.Recovery)
		}
		if _, err = openClientNamed(args[0], item.Sealed, clientBinding(item.Tenant, f.entity, item.ID, f.field, args[0]), recoveryIdentity, writers); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Recovery key %s opens %s.\n", record.Info.Recovery, args[0])
		return err
	}
	return cmd
}
