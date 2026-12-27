package sqlite

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/store"
)

// indexedDB holds an entity with every kind of index that Entitybase creates.
func indexedDB(t *testing.T, path string) {
	t.Helper()
	db := openMaintenanceTestDB(t, path)
	schema := store.EntitySchema{
		Name:         "people",
		Fields:       []store.Field{{Name: "name", Kind: "string"}, {Name: "city", Kind: "string"}, {Name: "tags", Kind: "array"}},
		Indexes:      [][]string{{"city"}, {"city", "name"}, {"tags"}},
		FoldIndexes:  []string{"name"},
		SearchFields: []string{"name"},
		Unique:       [][]string{{"name"}},
	}
	err := db.WithTx(t.Context(), func(tx store.Tx) error {
		_, err := tx.PublishEntity(t.Context(), schema, []byte("{}"), "hash", "")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.writer.ExecContext(t.Context(), `INSERT INTO ent_people(id,revision,schema_version,data,created_at,updated_at,change_seq) VALUES('1',1,1,'{"name":"Rossi","city":"Roma","tags":["a"]}','t','t',1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBackupAndRestoreWithEveryIndex(t *testing.T) {
	dir := t.TempDir()
	live, backup, restored := filepath.Join(dir, "live.db"), filepath.Join(dir, "backup.db"), filepath.Join(dir, "restored.db")
	indexedDB(t, live)
	if err := Backup(t.Context(), live, backup, 0); err != nil {
		t.Fatal(err)
	}
	// The second restore also preserves the previous database.
	for range 2 {
		if err := Restore(t.Context(), backup, restored, 0); err != nil {
			t.Fatal(err)
		}
	}
	db := openMaintenanceTestDB(t, restored)
	for query, want := range map[string]string{
		"SELECT sql LIKE '%eb_fold%' FROM sqlite_schema WHERE name='idx_fold_6_people_name'":                                              "1",
		"SELECT id FROM ent_people WHERE eb_fold(CASE WHEN json_type(data,'$.name')='text' THEN json_extract(data,'$.name') END)='rossi'": "1",
		"SELECT count(*) FROM " + quote(searchName("people", "words")) + " WHERE content MATCH 'rossi'":                                   "1",
		"SELECT count(*) FROM " + quote(membershipName("people", "table_tags")):                                                           "1",
	} {
		var got string
		if err := db.reader.QueryRowContext(t.Context(), query).Scan(&got); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", query, got, err, want)
		}
	}
}

func TestRestoreRefusesUnexpectedSchema(t *testing.T) {
	dir := t.TempDir()
	trigger := quote(searchName("people", "insert"))
	replaceTrigger := "DROP TRIGGER " + trigger + "; CREATE TRIGGER " + trigger + " AFTER INSERT ON ent_people BEGIN "
	for name, statement := range map[string]string{
		"view":                "CREATE VIEW extra AS SELECT 1",
		"table":               "CREATE TABLE extra(a)",
		"index":               "CREATE TABLE extra(a); CREATE INDEX idx_people ON extra(a)",
		"trigger name":        "CREATE TRIGGER extra AFTER INSERT ON ent_people BEGIN SELECT 1; END",
		"trigger on base":     "CREATE TRIGGER extra AFTER UPDATE ON sync_state BEGIN SELECT 1; END",
		"virtual table":       "CREATE VIRTUAL TABLE extra USING fts5(a)",
		"changed virtual":     "DROP TABLE " + quote(searchName("people", "parts")) + "; CREATE VIRTUAL TABLE " + quote(searchName("people", "parts")) + " USING fts5(content)",
		"function":            replaceTrigger + "SELECT load_extension('x'); END",
		"quoted function":     replaceTrigger + `SELECT "LOAD_extension" /* a ( */ ('x'); END`,
		"bracketed function":  replaceTrigger + "SELECT [load_extension] -- a\n ('x'); END",
		"function in a table": "CREATE TABLE ent_other(a CHECK(rtreecheck(a)))",
		"module":              replaceTrigger + "INSERT INTO audit_logs(id) SELECT name FROM dbstat; END",
		"quoted module":       replaceTrigger + "INSERT INTO audit_logs(id) SELECT name FROM 'dbstat'; END",
		"pragma":              replaceTrigger + "INSERT INTO audit_logs(id) SELECT name FROM pragma_function_list; END",
	} {
		t.Run(name, func(t *testing.T) {
			source := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".db")
			indexedDB(t, source)
			execMaintenanceSQL(t, source, statement)
			target := filepath.Join(dir, "target.db")
			err := Restore(t.Context(), source, target, 0)
			if err == nil || !strings.Contains(err.Error(), "in the database schema") {
				t.Errorf("restore = %v, want an unexpected object", err)
			}
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("refused restore left a database: %v", err)
			}
		})
	}
}
