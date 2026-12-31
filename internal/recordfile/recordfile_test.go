package recordfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
)

const testID = "018f0000-0000-7000-8000-000000000001"

func readAll(t *testing.T, input string, max int) ([]Record, error) {
	t.Helper()
	r := NewReader(strings.NewReader(input), max)
	var records []Record
	for {
		rec, err := r.Next()
		if err == io.EOF {
			return records, nil
		}
		if err != nil {
			return records, err
		}
		records = append(records, rec)
	}
}

func TestWriterReaderRoundTrip(t *testing.T) {
	var b bytes.Buffer
	w := NewWriter(&b)
	if err := w.Write(Record{Entity: "tasks", ID: testID, Data: map[string]any{"markup": "<b>&", "n": json.Number("1.2300e+04")}}); err != nil {
		t.Fatal(err)
	}
	if err := w.Write(Record{Entity: "notes", Data: map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(b.String(), `"format"`) != 1 {
		t.Fatalf("header count: %s", b.String())
	}
	if strings.Contains(b.String(), `\u003c`) || !strings.Contains(b.String(), "1.2300e+04") {
		t.Fatalf("writer changed data: %s", b.String())
	}
	records, err := readAll(t, b.String(), 4096)
	if err != nil || len(records) != 2 {
		t.Fatalf("records=%v err=%v", records, err)
	}
	if records[0].Data["n"].(json.Number).String() != "1.2300e+04" {
		t.Fatalf("number lost precision: %#v", records[0].Data["n"])
	}
}

func TestReaderRejectsInvalidInputs(t *testing.T) {
	header := `{"format":"entitybase-records","version":1}`
	valid := `{"entity":"tasks","id":"` + testID + `","data":{}}`
	cases := []struct{ name, input, want string }{
		{"missing header", valid, "header"},
		{"other header", `{"format":"other","version":1}` + "\n", "header"},
		{"newer version", `{"format":"entitybase-records","version":2}` + "\n", "newer format version"},
		{"unknown top member", header + "\n" + `{"entity":"tasks","data":{},"extra":1}` + "\n", "unknown member"},
		{"duplicate top member", header + "\n" + `{"entity":"tasks","entity":"notes","data":{}}` + "\n", "duplicate member"},
		{"duplicate data member", header + "\n" + `{"entity":"tasks","data":{"x":1,"x":2}}` + "\n", "duplicate member"},
		{"nested duplicate", header + "\n" + `{"entity":"tasks","data":{"x":{"y":1,"y":2}}}` + "\n", "duplicate member"},
		{"trailing content", header + "\n" + `{"entity":"tasks","data":{}} {}` + "\n", "trailing content"},
		{"non-object data", header + "\n" + `{"entity":"tasks","data":[]}` + "\n", "data must be an object"},
		{"invalid entity", header + "\n" + `{"entity":"Tasks","data":{}}` + "\n", "entity name"},
		{"invalid id", header + "\n" + `{"entity":"tasks","id":"018f0000-0000-4000-8000-000000000000","data":{}}` + "\n", "record ID"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readAll(t, tc.input, 4096)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "{\"") {
				t.Fatalf("error quoted content: %v", err)
			}
		})
	}
}

func TestReaderLineRules(t *testing.T) {
	input := "\r\n{" + `"format":"entitybase-records","version":1}` + "\r\n\r\n{" + `"entity":"tasks","data":{"x":1}}`
	records, err := readAll(t, input, 100)
	if err != nil || len(records) != 1 || records[0].Line != 4 {
		t.Fatalf("records=%v err=%v", records, err)
	}
	line := `{"entity":"tasks","data":{}}` + strings.Repeat(" ", 20)
	if _, err := readAll(t, `{"format":"entitybase-records","version":1}`+"\n"+line+"\r\n", len(line)); err != nil {
		t.Fatalf("CRLF at limit: %v", err)
	}
	longLine := `{"entity":"tasks","data":{}}` + strings.Repeat(" ", 40)
	_, err = readAll(t, "{"+`"format":"entitybase-records","version":1}`+"\n"+longLine+"\n", 50)
	var lineErr *LineError
	if !errors.As(err, &lineErr) || lineErr.Line != 2 {
		t.Fatalf("line error = %v", err)
	}
	_, err = readAll(t, "{"+`"format":"entitybase-records","version":1}`+"\n"+`{"entity":"tasks","data":{}}`+"\xff", 100)
	if err == nil || !strings.Contains(err.Error(), "invalid UTF-8") {
		t.Fatalf("UTF-8 error = %v", err)
	}
}

func TestOrder(t *testing.T) {
	records := []Record{{Entity: "tasks", ID: "A", Line: 1, Data: map[string]any{"parent": "B"}}, {Entity: "tasks", ID: "B", Line: 2, Data: map[string]any{}}, {Entity: "tasks", ID: "C", Line: 3, Data: map[string]any{}}}
	order, err := Order(records, map[string][]Relation{"tasks": {{Field: "parent", TargetEntity: "tasks"}}})
	if err != nil || !reflect.DeepEqual(order, []int{1, 2, 0}) {
		t.Fatalf("order=%v err=%v", order, err)
	}
	_, err = Order([]Record{{Entity: "tasks", ID: "A", Line: 2}, {Entity: "tasks", ID: "A", Line: 8}}, nil)
	var dup *DuplicateIDError
	if !errors.As(err, &dup) || dup.FirstLine != 2 || dup.SecondLine != 8 {
		t.Fatalf("duplicate error=%v", err)
	}
	list := []Record{{Entity: "tasks", ID: "A", Data: map[string]any{"refs": []any{"B", "outside"}}}, {Entity: "tasks", ID: "B", Data: map[string]any{}}}
	order, err = Order(list, map[string][]Relation{"tasks": {{Field: "refs", TargetEntity: "tasks", Many: true}}})
	if err != nil || !reflect.DeepEqual(order, []int{1, 0}) {
		t.Fatalf("list order=%v err=%v", order, err)
	}
}

func TestOrderCycles(t *testing.T) {
	records := []Record{{Entity: "tasks", ID: "A", Line: 10, Data: map[string]any{"ref": "B"}}, {Entity: "tasks", ID: "B", Line: 20, Data: map[string]any{"ref": "A"}}, {Entity: "tasks", ID: "C", Line: 30, Data: map[string]any{"ref": "C"}}}
	_, err := Order(records, map[string][]Relation{"tasks": {{Field: "ref", TargetEntity: "tasks"}}})
	var cycle *CycleError
	if !errors.As(err, &cycle) || len(cycle.Cycles) != 2 || len(cycle.Cycles[0]) != 2 || len(cycle.Cycles[1]) != 1 {
		t.Fatalf("cycle error=%v", err)
	}
}

func TestOrderLongChain(t *testing.T) {
	const n = 100000
	records := make([]Record, n)
	for i := range records {
		id := fmt.Sprintf("%d", i)
		data := map[string]any{}
		if i > 0 {
			data["ref"] = fmt.Sprintf("%d", i-1)
		}
		records[i] = Record{Entity: "tasks", ID: id, Data: data}
	}
	order, err := Order(records, map[string][]Relation{"tasks": {{Field: "ref", TargetEntity: "tasks"}}})
	if err != nil || len(order) != n || order[0] != 0 || order[n-1] != n-1 {
		t.Fatalf("chain result len=%d err=%v", len(order), err)
	}
}

func FuzzReader(f *testing.F) {
	f.Add(`{"format":"entitybase-records","version":1}` + "\n" + `{"entity":"tasks","data":{"n":12345678901234567890}}`)
	f.Add("garbage")
	f.Fuzz(func(t *testing.T, input string) {
		r := NewReader(strings.NewReader(input), 1<<16)
		for i := 0; i < 100; i++ {
			rec, err := r.Next()
			if err != nil {
				break
			}
			var b bytes.Buffer
			w := NewWriter(&b)
			if err := w.Write(rec); err != nil {
				t.Fatal(err)
			}
			out, err := readAll(t, b.String(), 1<<16)
			if err != nil || len(out) != 1 || out[0].Entity != rec.Entity || out[0].ID != rec.ID || !reflect.DeepEqual(out[0].Data, rec.Data) {
				t.Fatalf("round trip failed: %v", err)
			}
		}
	})
}

func TestEmptyValuesSurviveARoundTrip(t *testing.T) {
	const line = `{"entity":"tasks","data":{"list":[],"none":null,"object":{},"text":"<&>"}}`
	r := NewReader(strings.NewReader(`{"format":"entitybase-records","version":1}`+"\n"+line), 1<<10)
	rec, err := r.Next()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := NewWriter(&b).Write(rec); err != nil || !strings.HasSuffix(b.String(), line+"\n") {
		t.Fatalf("err=%v got=%s", err, b.String())
	}
}

func TestFileWithoutRecords(t *testing.T) {
	var b bytes.Buffer
	if err := NewWriter(&b).Header(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewReader(&b, 1<<10).Next(); err != io.EOF {
		t.Fatalf("err=%v, want EOF", err)
	}
}

func TestDeepNestingIsRefused(t *testing.T) {
	deep := strings.Repeat("[", 5_000_000)
	r := NewReader(strings.NewReader(`{"format":"entitybase-records","version":1}`+"\n"+`{"entity":"a","data":{"x":`+deep), 10<<20)
	if _, err := r.Next(); err == nil {
		t.Fatalf("err=%v", err)
	}
}
