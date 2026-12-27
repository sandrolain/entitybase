package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type schemaObject struct{ kind, name, table, sql string }

// referenceDB returns an empty database with the current schema.
func referenceDB(ctx context.Context) (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := (&DB{writer: db}).migrate(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return db, nil
}

func schemaObjects(ctx context.Context, db *sql.DB) (_ []schemaObject, err error) {
	rows, err := db.QueryContext(ctx, "SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var out []schemaObject
	for rows.Next() {
		var o schemaObject
		if err := rows.Scan(&o.kind, &o.name, &o.table, &o.sql); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func queryNames(ctx context.Context, db *sql.DB, query string) (_ []string, err error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// checkUntrustedSchema accepts only the kinds of objects that Entitybase
// creates, before anything evaluates the expressions they contain. It takes
// the place of trusted_schema(OFF), which also refuses the fold indexes: the
// driver cannot mark their function as innocuous.
func checkUntrustedSchema(ctx context.Context, db *sql.DB) (err error) {
	reference, err := referenceDB(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, reference.Close()) }()
	// 0x200000 is SQLITE_INNOCUOUS.
	functions, err := queryNames(ctx, reference, "SELECT DISTINCT lower(name) FROM pragma_function_list WHERE flags & 0x200000 = 0")
	if err != nil {
		return err
	}
	functions = slices.DeleteFunc(functions, func(name string) bool { return name == foldFunction })
	modules, err := queryNames(ctx, reference, "SELECT lower(name) FROM pragma_module_list")
	if err != nil {
		return err
	}
	base, err := schemaObjects(ctx, reference)
	if err != nil {
		return err
	}
	// Reading the schema and its names does not evaluate any expression.
	objects, err := schemaObjects(ctx, db)
	if err != nil {
		return err
	}
	var virtual []schemaObject
	for _, o := range objects {
		if o.kind == "table" && strings.HasPrefix(strings.ToUpper(strings.TrimSpace(o.sql)), "CREATE VIRTUAL") {
			virtual = append(virtual, o)
			continue
		}
		if o.kind == "view" || unsafeSQL(o.sql, functions, modules) {
			return fmt.Errorf("unexpected %s %q in the database schema", o.kind, o.name)
		}
	}
	entities, err := queryNames(ctx, db, "SELECT name FROM entities")
	if err != nil {
		return err
	}
	known := map[[2]string]bool{}
	for _, o := range base {
		known[[2]string{o.kind, o.name}] = true
	}
	tables := map[string]bool{}
	searches := map[string]string{}
	for _, entity := range entities {
		if _, err := table(entity); err != nil {
			return err
		}
		tables["ent_"+entity] = true
		tables[searchName(entity, "ids")] = true
		for part, statement := range searchTables(entity) {
			tables[part] = true
			searches[part] = statement
			for _, suffix := range []string{"data", "idx", "content", "docsize", "config"} {
				tables[part+"_"+suffix] = true
			}
		}
		for _, event := range []string{"insert", "update", "delete"} {
			known[[2]string{"trigger", searchName(entity, event)}] = true
		}
	}
	for _, o := range virtual {
		if searches[o.name] != o.sql {
			return fmt.Errorf("unexpected %s %q in the database schema", o.kind, o.name)
		}
	}
	for _, o := range objects {
		member := slices.ContainsFunc(entities, func(entity string) bool {
			return strings.HasPrefix(o.table, membershipPrefix(entity)) || (o.kind == "trigger" && strings.HasPrefix(o.name, membershipPrefix(entity)) && o.table == "ent_"+entity)
		})
		internal := strings.HasPrefix(o.name, "sqlite_")
		if !known[[2]string{o.kind, o.name}] && !member && !internal && (o.kind == "trigger" || !tables[o.table]) {
			return fmt.Errorf("unexpected %s %q in the database schema", o.kind, o.name)
		}
	}
	return nil
}

// unsafeSQL reports whether a schema statement calls one of functions, or
// names one of modules: the virtual tables built into SQLite.
func unsafeSQL(statement string, functions, modules []string) bool {
	for i := 0; i < len(statement); {
		if next := skipBlank(statement, i); next != i {
			i = next
			continue
		}
		word, next := sqlWord(statement, i)
		if next == i {
			i++
			continue
		}
		i = next
		word = strings.ToLower(word)
		if strings.HasPrefix(word, "pragma_") || slices.Contains(modules, word) {
			return true
		}
		if after := skipBlank(statement, i); after < len(statement) && statement[after] == '(' && slices.Contains(functions, word) {
			return true
		}
	}
	return false
}

// skipBlank returns the position after white space and comments.
func skipBlank(s string, i int) int {
	for i < len(s) {
		switch {
		case strings.IndexByte(" \t\r\n\f", s[i]) >= 0:
			i++
		case strings.HasPrefix(s[i:], "--"):
			end := strings.IndexByte(s[i:], '\n')
			if end < 0 {
				return len(s)
			}
			i += end + 1
		case strings.HasPrefix(s[i:], "/*"):
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				return len(s)
			}
			i += end + 4
		default:
			return i
		}
	}
	return i
}

// sqlWord returns the identifier or quoted text at i, and the position after
// it. SQLite accepts names in any of its quotes.
func sqlWord(s string, i int) (string, int) {
	quote := s[i]
	switch quote {
	case '"', '\'', '`':
		var word strings.Builder
		for i++; i < len(s); i++ {
			if s[i] == quote {
				if i+1 == len(s) || s[i+1] != quote {
					return word.String(), i + 1
				}
				i++
			}
			word.WriteByte(s[i])
		}
		return word.String(), len(s)
	case '[':
		end := strings.IndexByte(s[i:], ']')
		if end < 0 {
			return s[i+1:], len(s)
		}
		return s[i+1 : i+end], i + end + 1
	}
	start := i
	for i < len(s) && (s[i] == '_' || s[i] == '$' || s[i] >= 0x80 || s[i]-'0' < 10 || (s[i]|0x20)-'a' < 26) {
		i++
	}
	return s[start:i], i
}
