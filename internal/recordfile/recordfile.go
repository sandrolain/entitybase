// Package recordfile reads and writes files of exported records, and finds the
// order in which their records can be created.
package recordfile

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"unicode/utf8"

	"github.com/google/uuid"
)

const formatName = "entitybase-records"
const formatVersion = 1

var entityPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type Record struct {
	Entity string
	ID     string
	Data   map[string]any
	Line   int
}

type Writer struct {
	w       io.Writer
	started bool
}

// Header writes the first line, once. Write calls it; a file without records
// needs it too.
func (w *Writer) Header() error {
	if w.started {
		return nil
	}
	w.started = true
	_, err := io.WriteString(w.w, `{"format":"entitybase-records","version":1}`+"\n")
	return err
}

func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

func (w *Writer) Write(record Record) error {
	if !validEntity(record.Entity) {
		return fmt.Errorf("invalid entity name")
	}
	if record.ID != "" && !validID(record.ID) {
		return fmt.Errorf("invalid record ID")
	}
	if record.Data == nil {
		record.Data = map[string]any{}
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(struct {
		Entity string         `json:"entity"`
		ID     string         `json:"id,omitempty"`
		Data   map[string]any `json:"data"`
	}{record.Entity, record.ID, record.Data}); err != nil {
		return err
	}
	if err := w.Header(); err != nil {
		return err
	}
	_, err := w.w.Write(b.Bytes())
	return err
}

type LineError struct {
	Line int
	Err  error
}

func (e *LineError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }
func (e *LineError) Unwrap() error { return e.Err }

type Reader struct {
	r    *bufio.Reader
	max  int
	line int
	init bool
}

func NewReader(r io.Reader, maxLineBytes int) *Reader {
	if maxLineBytes < 1 {
		maxLineBytes = 1
	}
	return &Reader{r: bufio.NewReader(r), max: maxLineBytes}
}

func (r *Reader) Next() (Record, error) {
	if !r.init {
		r.init = true
		line, n, err := r.readNonempty()
		if err != nil {
			if err == io.EOF {
				return Record{}, &LineError{Line: r.line + 1, Err: errors.New("missing header")}
			}
			return Record{}, err
		}
		if n != 0 {
			return Record{}, &LineError{Line: r.line, Err: errors.New("line exceeds limit")}
		}
		v, err := decodeObject(line)
		if err != nil {
			return Record{}, &LineError{Line: r.line, Err: err}
		}
		if err := validateHeader(v); err != nil {
			return Record{}, &LineError{Line: r.line, Err: err}
		}
	}
	for {
		line, overflow, err := r.readLine()
		if err == io.EOF && len(line) == 0 {
			return Record{}, io.EOF
		}
		if err != nil && err != io.EOF {
			return Record{}, err
		}
		if overflow {
			return Record{}, &LineError{Line: r.line, Err: errors.New("line exceeds limit")}
		}
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !utf8.Valid(line) {
			return Record{}, &LineError{Line: r.line, Err: errors.New("invalid UTF-8")}
		}
		if len(bytes.TrimSpace(line)) == 0 {
			if err == io.EOF {
				return Record{}, io.EOF
			}
			continue
		}
		v, parseErr := decodeObject(line)
		if parseErr != nil {
			return Record{}, &LineError{Line: r.line, Err: parseErr}
		}
		rec, parseErr := decodeRecord(v)
		if parseErr != nil {
			return Record{}, &LineError{Line: r.line, Err: parseErr}
		}
		rec.Line = r.line
		return rec, nil
	}
}

func (r *Reader) readNonempty() ([]byte, int, error) {
	for {
		b, overflow, err := r.readLine()
		if err != nil && err != io.EOF {
			return nil, 0, err
		}
		b = bytes.TrimSuffix(b, []byte("\r"))
		if !utf8.Valid(b) {
			return nil, 0, &LineError{Line: r.line, Err: errors.New("invalid UTF-8")}
		}
		if overflow {
			return nil, 1, nil
		}
		if len(bytes.TrimSpace(b)) == 0 {
			if err == io.EOF {
				return nil, 0, io.EOF
			}
			continue
		}
		return b, 0, nil
	}
}

func (r *Reader) readLine() ([]byte, bool, error) {
	var b []byte
	overflow := false
	for {
		part, err := r.r.ReadSlice('\n')
		if len(b)+len(part) > r.max+2 {
			overflow = true
		}
		if !overflow {
			b = append(b, part...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		r.line++
		if len(b) > 0 && b[len(b)-1] == '\n' {
			b = b[:len(b)-1]
		}
		if len(b) > 0 && b[len(b)-1] == '\r' {
			b = b[:len(b)-1]
		}
		if len(b) > r.max {
			overflow = true
		}
		return b, overflow, err
	}
}

func decodeObject(line []byte) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(line))
	d.UseNumber()
	v, err := parseValue(d)
	if err != nil {
		if errors.Is(err, errDuplicate) {
			return nil, err
		}
		return nil, errors.New("invalid JSON")
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("trailing content")
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("expected object")
	}
	return m, nil
}

var errDuplicate = errors.New("duplicate member")

// parseValue refuses repeated members. The token reader limits the nesting.
func parseValue(d *json.Decoder) (any, error) {
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := t.(json.Delim)
	if !ok {
		return t, nil
	}
	switch delim {
	case '{':
		m := map[string]any{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, ok := k.(string)
			if !ok {
				return nil, errors.New("invalid object key")
			}
			if _, exists := m[key]; exists {
				return nil, errDuplicate
			}
			v, err := parseValue(d)
			if err != nil {
				return nil, err
			}
			m[key] = v
		}
		_, err := d.Token()
		return m, err
	case '[':
		a := []any{}
		for d.More() {
			v, err := parseValue(d)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err := d.Token()
		return a, err
	default:
		return nil, errors.New("invalid JSON")
	}
}

func validateHeader(m map[string]any) error {
	if m["format"] != formatName {
		return errors.New("missing or invalid header")
	}
	if err := allowed(m, "format", "version"); err != nil {
		return err
	}
	v, ok := m["version"].(json.Number)
	if !ok {
		return errors.New("missing or invalid header")
	}
	if v.String() != "1" {
		if n, _ := v.Float64(); n > formatVersion {
			return fmt.Errorf("unsupported newer format version %s", v)
		}
		return errors.New("missing or invalid header")
	}
	return nil
}

func decodeRecord(m map[string]any) (Record, error) {
	if err := allowed(m, "entity", "id", "data"); err != nil {
		return Record{}, err
	}
	entity, ok := m["entity"].(string)
	if !ok || !validEntity(entity) {
		return Record{}, errors.New("invalid entity name")
	}
	id := ""
	if raw, exists := m["id"]; exists {
		id, ok = raw.(string)
		if !ok || !validID(id) {
			return Record{}, errors.New("invalid record ID")
		}
	}
	data, ok := m["data"].(map[string]any)
	if !ok {
		return Record{}, errors.New("data must be an object")
	}
	return Record{Entity: entity, ID: id, Data: data}, nil
}

func allowed(m map[string]any, keys ...string) error {
	set := make(map[string]bool, len(keys))
	for _, key := range keys {
		set[key] = true
	}
	for key := range m {
		if !set[key] {
			return errors.New("unknown member")
		}
	}
	return nil
}

func validEntity(s string) bool { return entityPattern.MatchString(s) }
func validID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s && u.Version() == 7 && u.Variant() == uuid.RFC4122
}

type Relation struct {
	Field        string
	TargetEntity string
	Many         bool
}

type RecordRef struct {
	Entity, ID string
	Line       int
}

type DuplicateIDError struct {
	Entity, ID            string
	FirstLine, SecondLine int
}

func (e *DuplicateIDError) Error() string {
	return fmt.Sprintf("duplicate ID in %s at lines %d and %d", e.Entity, e.FirstLine, e.SecondLine)
}

type CycleError struct{ Cycles [][]RecordRef }

func (e *CycleError) Error() string {
	return fmt.Sprintf("record reference cycle (%d circles)", len(e.Cycles))
}

func Order(records []Record, relations map[string][]Relation) ([]int, error) {
	ids := make(map[string]int, len(records))
	for i, rec := range records {
		if rec.ID == "" {
			continue
		}
		key := rec.Entity + "\x00" + rec.ID
		if prev, ok := ids[key]; ok {
			return nil, &DuplicateIDError{rec.Entity, rec.ID, lineNum(records[prev], prev), lineNum(rec, i)}
		}
		ids[key] = i
	}
	deps := make([][]int, len(records))
	next := make([][]int, len(records))
	indegree := make([]int, len(records))
	for i, rec := range records {
		for _, rel := range relations[rec.Entity] {
			v, ok := rec.Data[rel.Field]
			if !ok {
				continue
			}
			refs := []any{v}
			if rel.Many {
				switch values := v.(type) {
				case []any:
					refs = values
				case []string:
					refs = make([]any, len(values))
					for i := range values {
						refs[i] = values[i]
					}
				default:
					continue
				}
			}
			for _, raw := range refs {
				id, ok := raw.(string)
				if !ok {
					continue
				}
				j, ok := ids[rel.TargetEntity+"\x00"+id]
				if !ok {
					continue
				}
				deps[i] = append(deps[i], j)
				next[j] = append(next[j], i)
				indegree[i]++
			}
		}
	}
	queue := make([]int, 0, len(records))
	for i, d := range indegree {
		if d == 0 {
			queue = append(queue, i)
		}
	}
	order := make([]int, 0, len(records))
	for head := 0; head < len(queue); head++ {
		i := queue[head]
		order = append(order, i)
		for _, j := range next[i] {
			indegree[j]--
			if indegree[j] == 0 {
				queue = append(queue, j)
			}
		}
	}
	if len(order) == len(records) {
		return order, nil
	}
	return nil, findCycles(records, deps, next)
}

func lineNum(r Record, index int) int {
	if r.Line > 0 {
		return r.Line
	}
	return index + 1
}

func findCycles(records []Record, deps, next [][]int) *CycleError {
	n := len(records)
	seen := make([]bool, n)
	finish := make([]int, 0, n)
	type frame struct{ v, at int }
	for root := 0; root < n; root++ {
		if seen[root] {
			continue
		}
		seen[root] = true
		stack := []frame{{v: root}}
		for len(stack) > 0 {
			f := &stack[len(stack)-1]
			if f.at < len(deps[f.v]) {
				w := deps[f.v][f.at]
				f.at++
				if !seen[w] {
					seen[w] = true
					stack = append(stack, frame{v: w})
				}
			} else {
				finish = append(finish, f.v)
				stack = stack[:len(stack)-1]
			}
		}
	}
	for i := range seen {
		seen[i] = false
	}
	var cycles [][]RecordRef
	for i := len(finish) - 1; i >= 0; i-- {
		root := finish[i]
		if seen[root] {
			continue
		}
		component := []int{}
		stack := []int{root}
		seen[root] = true
		for len(stack) > 0 {
			v := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			component = append(component, v)
			for _, w := range next[v] {
				if !seen[w] {
					seen[w] = true
					stack = append(stack, w)
				}
			}
		}
		if len(component) > 1 || hasEdge(deps[root], root) {
			sort.Ints(component)
			c := make([]RecordRef, len(component))
			for j, v := range component {
				c[j] = RecordRef{records[v].Entity, records[v].ID, lineNum(records[v], v)}
			}
			cycles = append(cycles, c)
		}
	}
	sort.Slice(cycles, func(i, j int) bool { return cycles[i][0].Line < cycles[j][0].Line })
	if len(cycles) > 20 {
		cycles = cycles[:20]
	}
	return &CycleError{Cycles: cycles}
}

func hasEdge(a []int, target int) bool {
	for _, v := range a {
		if v == target {
			return true
		}
	}
	return false
}
