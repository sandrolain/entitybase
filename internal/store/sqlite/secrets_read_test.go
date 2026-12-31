package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestReadSecretRecipientsWithoutSecretsTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE entities(name TEXT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	recipients, err := ReadSecretRecipients(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(recipients) != 0 {
		t.Fatalf("recipients = %v, want none", recipients)
	}
}
