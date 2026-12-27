package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sandrolain/entitybase/internal/store"
)

const (
	maxSearchBytes  = 256
	maxSearchWords  = 20
	maxSearchOffset = 10000
)

func searchName(entity, part string) string {
	return fmt.Sprintf("search_%d_%s_%s", len(entity), entity, part)
}

// searchTables returns the statements of the full-text tables of an entity.
func searchTables(entity string) map[string]string {
	words, parts := searchName(entity, "words"), searchName(entity, "parts")
	return map[string]string{
		words: "CREATE VIRTUAL TABLE " + quote(words) + " USING fts5(content,tokenize='unicode61 remove_diacritics 2')",
		parts: "CREATE VIRTUAL TABLE " + quote(parts) + " USING fts5(content,tokenize='trigram')",
	}
}

// searchText concatenates the string search fields of the given row.
func searchText(row string, fields []string) (string, error) {
	parts := make([]string, len(fields))
	for i, field := range fields {
		path, ok := jsonPath(field)
		if !ok {
			return "", fmt.Errorf("invalid search field %q", field)
		}
		value := row + ".data,'" + path + "'"
		parts[i] = "CASE WHEN json_type(" + value + ")='text' THEN json_extract(" + value + ") ELSE '' END"
	}
	return strings.Join(parts, "||char(10)||"), nil
}

// syncSearchIndexes keeps a word index and a trigram index, filled by
// triggers, and rebuilds them when the search fields change.
func (t *transaction) syncSearchIndexes(ctx context.Context, s store.EntitySchema, source string) error {
	ids, words, parts := searchName(s.Name, "ids"), searchName(s.Name, "words"), searchName(s.Name, "parts")
	triggers := []string{searchName(s.Name, "insert"), searchName(s.Name, "update"), searchName(s.Name, "delete")}
	type object struct{ name, sql string }
	var desired []object
	if len(s.SearchFields) > 0 {
		text, err := searchText("NEW", s.SearchFields)
		if err != nil {
			return err
		}
		docid := "(SELECT docid FROM " + quote(ids) + " WHERE record_id=OLD.id)"
		remove := "DELETE FROM " + quote(words) + " WHERE rowid=" + docid + ";" +
			"DELETE FROM " + quote(parts) + " WHERE rowid=" + docid + ";" +
			"DELETE FROM " + quote(ids) + " WHERE record_id=OLD.id;"
		add := "INSERT INTO " + quote(ids) + " (record_id) VALUES (NEW.id);"
		for _, index := range []string{words, parts} {
			add += "INSERT INTO " + quote(index) + " (rowid,content) SELECT docid," + text + " FROM " + quote(ids) + " WHERE record_id=NEW.id;"
		}
		trigger := func(i int, when, body string) object {
			return object{triggers[i], "CREATE TRIGGER " + quote(triggers[i]) + " AFTER " + when + " ON " + source + " BEGIN " + body + " END"}
		}
		desired = []object{
			{ids, "CREATE TABLE " + quote(ids) + " (docid INTEGER PRIMARY KEY,record_id TEXT NOT NULL UNIQUE)"},
			{words, searchTables(s.Name)[words]},
			{parts, searchTables(s.Name)[parts]},
			trigger(0, "INSERT", add),
			trigger(1, "UPDATE OF data,id", remove+add),
			trigger(2, "DELETE", remove),
		}
	}
	existing := map[string]string{}
	for _, name := range append([]string{ids, words, parts}, triggers...) {
		var sql string
		err := t.conn.QueryRowContext(ctx, "SELECT ifnull(max(sql),'') FROM sqlite_schema WHERE name=?", name).Scan(&sql)
		if err != nil {
			return mapError(err)
		}
		if sql != "" {
			existing[name] = sql
		}
	}
	current := len(existing) == len(desired)
	for _, o := range desired {
		current = current && existing[o.name] == o.sql
	}
	if current {
		return nil
	}
	var statements []string
	for _, name := range triggers {
		statements = append(statements, "DROP TRIGGER IF EXISTS "+quote(name))
	}
	for _, name := range []string{words, parts, ids} {
		statements = append(statements, "DROP TABLE IF EXISTS "+quote(name))
	}
	for _, o := range desired {
		statements = append(statements, o.sql)
	}
	if len(desired) > 0 {
		text, err := searchText("src", s.SearchFields)
		if err != nil {
			return err
		}
		statements = append(statements, "INSERT INTO "+quote(ids)+" (record_id) SELECT id FROM "+source)
		for _, index := range []string{words, parts} {
			statements = append(statements, "INSERT INTO "+quote(index)+" (rowid,content) SELECT m.docid,"+text+
				" FROM "+source+" AS src JOIN "+quote(ids)+" AS m ON m.record_id=src.id")
		}
	}
	for _, statement := range statements {
		if _, err := t.conn.ExecContext(ctx, statement); err != nil {
			return mapError(err)
		}
	}
	return nil
}

// matchExpression quotes the user text, so it is never read as query syntax.
func matchExpression(search store.Search) (string, error) {
	text := strings.TrimSpace(search.Text)
	if len(text) > maxSearchBytes || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", store.ErrInvalidSearch
	}
	quoted := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	if search.Substring {
		if utf8.RuneCountInString(text) < 3 {
			return "", store.ErrInvalidSearch
		}
		return quoted(text), nil
	}
	var words []string
	for _, word := range strings.Fields(text) {
		if strings.IndexFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			words = append(words, quoted(word))
		}
	}
	if len(words) == 0 || len(words) > maxSearchWords {
		return "", store.ErrInvalidSearch
	}
	return strings.Join(words, " AND "), nil
}

// searchCursor is an offset bound to one query: relevance scores are not stable
// enough across writes to be used as a key.
type searchCursor struct {
	Query  string `json:"search"`
	Offset int    `json:"offset"`
}

func searchFingerprint(q store.FindQuery) (string, error) {
	raw, err := json.Marshal([]any{q.Schema.Name, q.Search, q.Filter})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16]), nil
}

func searchOffset(encoded, fingerprint string) (int, error) {
	if encoded == "" {
		return 0, nil
	}
	if len(encoded) > maxCursorLength {
		return 0, store.ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return 0, store.ErrInvalidCursor
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var c searchCursor
	if err := d.Decode(&c); err != nil || !errors.Is(d.Decode(new(any)), io.EOF) ||
		c.Query != fingerprint || c.Offset < 1 || c.Offset > maxSearchOffset {
		return 0, store.ErrInvalidCursor
	}
	return c.Offset, nil
}

// searchIn returns one page of hits; where already holds filter and access.
func searchIn(ctx context.Context, tx querier, q store.FindQuery, where string, args []any) (page store.Page, err error) {
	if len(q.Schema.SearchFields) == 0 || len(q.Sort) > 0 {
		return page, store.ErrInvalidSearch
	}
	match, err := matchExpression(*q.Search)
	if err != nil {
		return page, err
	}
	fingerprint, err := searchFingerprint(q)
	if err != nil {
		return page, err
	}
	offset, err := searchOffset(q.Cursor, fingerprint)
	if err != nil {
		return page, err
	}
	index := searchName(q.Schema.Name, "words")
	if q.Search.Substring {
		index = searchName(q.Schema.Name, "parts")
	}
	tbl, _ := table(q.Schema.Name)
	// The record table is the inner loop, reached by primary key.
	from := " FROM (SELECT rowid AS docid,rank AS score FROM " + quote(index) + " WHERE " + quote(index) + " MATCH ?) AS hits" +
		" CROSS JOIN " + quote(searchName(q.Schema.Name, "ids")) + " AS m ON m.docid=hits.docid" +
		" CROSS JOIN " + tbl + " ON " + tbl + ".id=m.record_id WHERE " + where
	args = append([]any{match}, args...)
	if q.Count {
		var total int
		if err = tx.QueryRowContext(ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
			return page, mapError(err)
		}
		page.Total = &total
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 200)
	rows, err := tx.QueryContext(ctx, "SELECT "+recordColumns+from+" ORDER BY hits.score,"+tbl+".id LIMIT ? OFFSET ?", append(args, limit+1, offset)...)
	if err != nil {
		return page, mapError(err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	page.Records = []store.Record{}
	var size int
	more := false
	for rows.Next() {
		record, e := recordScan(rows)
		if e != nil {
			return page, e
		}
		if len(page.Records) == limit || len(page.Records) > 0 && size+len(record.Data) > pageDataLimit {
			more = true
			break
		}
		size += len(record.Data)
		page.Records = append(page.Records, record)
	}
	if err = rows.Err(); err != nil {
		return page, mapError(err)
	}
	if next := offset + len(page.Records); more && next <= maxSearchOffset {
		raw, err := json.Marshal(searchCursor{fingerprint, next})
		if err != nil {
			return page, err
		}
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}
