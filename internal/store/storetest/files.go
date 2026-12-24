package storetest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sandrolain/entitybase/internal/store"
)

func fileTests(t *testing.T, f Factory) {
	t.Run("record file lifecycle", func(t *testing.T) {
		ctx := context.Background()
		db := f(t)
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		root := store.EntitySchema{Name: "roots", TrashRetention: time.Hour}
		child := store.EntitySchema{Name: "children", Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}}, Relations: map[string]store.Relation{"parent": {Entity: "roots", Kind: "one", OnDelete: "cascade"}}}
		add := func(tx store.Tx, entity, id string) error {
			return tx.InsertRecord(ctx, entity, store.Record{ID: id, Data: []byte("{}"), Revision: 1})
		}
		file := func(id, entity, record, field string) store.File {
			return store.File{ID: id, Entity: entity, RecordID: record, Field: field, Name: id + ".txt", ContentType: "text/plain", Size: 7, SHA256: "sum", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		must(db.WithTx(ctx, func(tx store.Tx) error {
			for _, definition := range []struct {
				schema store.EntitySchema
				raw    string
			}{{root, `{"name":"roots","schema":{"type":"object","properties":{}}}`}, {child, `{"name":"children","schema":{"type":"object","properties":{"parent":{"type":"string"}}},"relations":{"parent":{"entity":"roots","kind":"one","onDelete":"cascade"}}}`}} {
				if _, err := tx.PublishEntity(ctx, definition.schema, []byte(definition.raw), "v1", ""); err != nil {
					return err
				}
			}
			if err := add(tx, root.Name, "r"); err != nil {
				return err
			}
			if err := tx.InsertRecord(ctx, child.Name, store.Record{ID: "c", Data: []byte(`{"parent":"r"}`), Revision: 1}); err != nil {
				return err
			}
			for _, x := range []store.File{file("z", root.Name, "r", "b"), file("a", root.Name, "r", "a"), file("b", root.Name, "r", "a"), file("cfile", child.Name, "c", "x")} {
				if err := tx.AddFile(ctx, x); err != nil {
					return err
				}
			}
			return nil
		}))
		got, err := db.ListFiles(ctx, root.Name, "r")
		must(err)
		if len(got) != 3 || got[0].ID != "a" || got[1].ID != "b" || got[2].ID != "z" {
			t.Fatalf("file order: %+v", got)
		}
		gotFile, err := db.GetFile(ctx, root.Name, "r", "a")
		must(err)
		if gotFile.Name != "a.txt" || gotFile.Size != 7 {
			t.Fatalf("file metadata: %+v", gotFile)
		}
		if _, err := db.GetFile(ctx, root.Name, "r", "missing"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("missing file: %v", err)
		}
		must(db.ReadSnapshot(ctx, func(view store.ReadSnapshot) error {
			files, err := view.ListFiles(ctx, root.Name, "r")
			if err != nil || len(files) != 3 {
				return fmt.Errorf("snapshot files: %v %v", files, err)
			}
			return nil
		}))
		ids, err := db.ExistingFiles(ctx, []string{"a", "cfile", "missing"})
		must(err)
		if !ids["a"] || !ids["cfile"] || ids["missing"] {
			t.Fatalf("existing files: %#v", ids)
		}
		// A failed outer transaction rolls back both the record deletion and its file metadata.
		failure := errors.New("rollback")
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			if err := tx.DeleteRecord(ctx, root, "r", 1); err != nil {
				return err
			}
			return failure
		}); err != failure {
			t.Fatalf("delete rollback: %v", err)
		}
		if _, err := db.GetFile(ctx, root.Name, "r", "a"); err != nil {
			t.Fatalf("rollback removed file: %v", err)
		}
		must(db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, "r", 1) }))
		if _, err := db.GetFile(ctx, root.Name, "r", "a"); err != nil {
			t.Fatalf("trash lost file: %v", err)
		}
		if _, err := db.GetFile(ctx, child.Name, "c", "cfile"); err != nil {
			t.Fatalf("cascade trash lost member file: %v", err)
		}
		var group string
		must(db.WithTx(ctx, func(tx store.Tx) error {
			page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: root})
			if err != nil {
				return err
			}
			if len(page.Roots) != 1 {
				return fmt.Errorf("trash roots: %+v", page)
			}
			group = page.Roots[0].GroupID
			return tx.RestoreTrash(ctx, store.TrashQuery{Schema: root}, group)
		}))
		if _, err := db.GetFile(ctx, root.Name, "r", "a"); err != nil {
			t.Fatalf("restore lost file: %v", err)
		}
		if _, err := db.GetFile(ctx, child.Name, "c", "cfile"); err != nil {
			t.Fatalf("restore lost cascade member file: %v", err)
		}
		must(db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, "r", 0) }))
		must(db.WithTx(ctx, func(tx store.Tx) error {
			page, err := tx.ListTrash(ctx, store.TrashQuery{Schema: root})
			if err != nil {
				return err
			}
			return tx.PurgeTrash(ctx, store.TrashQuery{Schema: root}, page.Roots[0].GroupID)
		}))
		if _, err := db.GetFile(ctx, root.Name, "r", "a"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("purge retained file: %v", err)
		}
		if _, err := db.GetFile(ctx, child.Name, "c", "cfile"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("purge retained cascade member file: %v", err)
		}
		must(db.WithTx(ctx, func(tx store.Tx) error {
			if err := add(tx, root.Name, "r"); err != nil {
				return err
			}
			return tx.AddFile(ctx, file("fresh", root.Name, "r", "x"))
		}))
		files, err := db.ListFiles(ctx, root.Name, "r")
		must(err)
		if len(files) != 1 || files[0].ID != "fresh" {
			t.Fatalf("reused record inherited files: %+v", files)
		}
	})
	t.Run("delete without trash and cascade", func(t *testing.T) {
		ctx := context.Background()
		db := f(t)
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		root := store.EntitySchema{Name: "roots"}
		child := store.EntitySchema{Name: "children", Fields: []store.Field{{Name: "parent", Kind: "string"}}, Indexes: [][]string{{"parent"}}, Relations: map[string]store.Relation{"parent": {Entity: "roots", Kind: "one", OnDelete: "cascade"}}}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			for _, d := range []struct {
				s   store.EntitySchema
				raw string
			}{{root, `{"name":"roots","schema":{"type":"object","properties":{}}}`}, {child, `{"name":"children","schema":{"type":"object","properties":{"parent":{"type":"string"}}},"relations":{"parent":{"entity":"roots","kind":"one","onDelete":"cascade"}}}`}} {
				if _, err := tx.PublishEntity(ctx, d.s, []byte(d.raw), "v1", ""); err != nil {
					return err
				}
			}
			for _, r := range []struct{ e, id, data string }{{"roots", "r", `{}`}, {"children", "c", `{"parent":"r"}`}} {
				if err := tx.InsertRecord(ctx, r.e, store.Record{ID: r.id, Data: []byte(r.data)}); err != nil {
					return err
				}
			}
			if err := tx.AddFile(ctx, store.File{ID: "rootfile", Entity: "roots", RecordID: "r"}); err != nil {
				return err
			}
			return tx.AddFile(ctx, store.File{ID: "childfile", Entity: "children", RecordID: "c"})
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, "r", 0) }); err != nil {
			t.Fatal(err)
		}
		for _, x := range []struct{ e, id string }{{"roots", "rootfile"}, {"children", "childfile"}} {
			if _, err := db.GetFile(ctx, x.e, map[string]string{"roots": "r", "children": "c"}[x.e], x.id); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("no-trash delete retained %s: %v", x.id, err)
			}
		}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			if err := tx.InsertRecord(ctx, "roots", store.Record{ID: "r", Data: []byte(`{}`)}); err != nil {
				return err
			}
			return tx.AddFile(ctx, store.File{ID: "newfile", Entity: "roots", RecordID: "r"})
		}); err != nil {
			t.Fatal(err)
		}
		files, err := db.ListFiles(ctx, "roots", "r")
		if err != nil || len(files) != 1 || files[0].ID != "newfile" {
			t.Fatalf("reused ID inherited files: %+v %v", files, err)
		}
	})
	t.Run("expiry and tombstone purge", func(t *testing.T) {
		ctx := context.Background()
		db := f(t)
		defer func() {
			if err := db.Close(); err != nil {
				t.Error(err)
			}
		}()
		root := store.EntitySchema{Name: "expiringfiles", TrashRetention: time.Nanosecond}
		if err := db.WithTx(ctx, func(tx store.Tx) error {
			if _, err := tx.PublishEntity(ctx, root, []byte(`{"name":"expiringfiles","schema":{"type":"object","properties":{}}}`), "v1", ""); err != nil {
				return err
			}
			if err := tx.InsertRecord(ctx, root.Name, store.Record{ID: "id", Data: []byte("{}")}); err != nil {
				return err
			}
			return tx.AddFile(ctx, store.File{ID: "expired", Entity: root.Name, RecordID: "id", Name: "x"})
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.WithTx(ctx, func(tx store.Tx) error { return tx.DeleteRecord(ctx, root, "id", 0) }); err != nil {
			t.Fatal(err)
		}
		p, ok := db.(interface {
			PurgeTombstones(context.Context, time.Time) error
		})
		if ok {
			if err := p.PurgeTombstones(ctx, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if _, err := db.GetFile(ctx, root.Name, "id", "expired"); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("expiry retained file: %v", err)
			}
		}
	})
}
