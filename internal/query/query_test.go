package query

import "testing"

type resolver map[string]Kind

func (r resolver) ResolveField(n string) (Kind, bool, bool) { k, ok := r[n]; return k, ok, ok }

type arrayResolver struct {
	resolver
	item Kind
}

func (r arrayResolver) ResolveArrayItem(string) (Kind, bool) { return r.item, r.item != "" }
func TestQueryCases(t *testing.T) {
	for _, tc := range []struct {
		s   string
		bad bool
	}{{`{"field":"x","op":"eq","value":1}`, false}, {`{"and":[{"field":"x","op":"eq","value":1}]}`, false}, {`{"or":[]}`, true}, {`{"and":[]}`, true}, {`{"field":"x","op":"bad","value":1}`, true}, {`{"field":"x","op":"in","value":[]}`, true}, {`{"field":"x","op":"eq","value":1,"z":1}`, true}, {`{"and":[],"or":[]}`, true}, {`[]`, true}, {`{"field":"x","op":"eq"}`, true}, {`{"field":"x","op":"in","value":[1]}`, false}, {`{"field":"x","op":"ne","value":null}`, false}} {
		_, e := ParseFilter([]byte(tc.s))
		if (e != nil) != tc.bad {
			t.Errorf("%s: %v", tc.s, e)
		}
	}
	for _, tc := range []struct {
		s   string
		bad bool
	}{{"a", false}, {"-a,b", false}, {"", false}, {"a,a", true}, {"a,b,c,d", true}, {"-", true}} {
		_, e := ParseSort(tc.s)
		if (e != nil) != tc.bad {
			t.Errorf("sort %q: %v", tc.s, e)
		}
	}
	f, _ := ParseFilter([]byte(`{"field":"flag","op":"lt","value":true}`))
	if f.Validate(resolver{"flag": "boolean"}) == nil {
		t.Error("expected boolean ordering error")
	}
	f, _ = ParseFilter([]byte(`{"field":"x","op":"eq","value":1}`))
	if f.Validate(resolver{}) == nil {
		t.Error("expected unknown field error")
	}
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"field":"tags","op":"contains","value":"blue"}`, true},
		{`{"field":"tags","op":"contains","value":null}`, false},
		{`{"field":"tags","op":"eq","value":"blue"}`, false},
		{`{"field":"tags","op":"contains","value":1}`, false},
		{`{"field":"name","op":"contains","value":"blue"}`, false},
	} {
		f, err := ParseFilter([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		got := f.Validate(arrayResolver{resolver: resolver{"tags": "array", "name": "string"}, item: "string"}) == nil
		if got != tc.valid {
			t.Errorf("%s valid=%v", tc.raw, got)
		}
	}
	keys, _ := ParseSort("tags")
	if ValidateSort(keys, arrayResolver{resolver: resolver{"tags": "array"}, item: "string"}) == nil {
		t.Error("expected array sort error")
	}
}
func FuzzParseFilter(f *testing.F) {
	for _, s := range []string{`{}`, `{"and":[]}`, `{"field":"a","op":"eq","value":1}`, `[]`, `null`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { _, _ = ParseFilter([]byte(s)) })
}
