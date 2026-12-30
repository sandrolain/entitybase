package document

import (
	"encoding/json"
	"errors"
	"math/big"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPatchExamples(t *testing.T) {
	cases := []struct{ name, doc, patch, want string }{
		{"add object", `{"foo":"bar"}`, `[{"op":"add","path":"/baz","value":"qux"}]`, `{"foo":"bar","baz":"qux"}`},
		{"remove object", `{"baz":"qux","foo":"bar"}`, `[{"op":"remove","path":"/baz"}]`, `{"foo":"bar"}`},
		{"replace", `{"baz":"qux","foo":"bar"}`, `[{"op":"replace","path":"/baz","value":"boo"}]`, `{"baz":"boo","foo":"bar"}`},
		{"test numeric", `{"a":[1,2,3]}`, `[{"op":"test","path":"/a/1","value":2.0}]`, `{"a":[1,2,3]}`},
		{"array add", `{"a":[1,3]}`, `[{"op":"add","path":"/a/1","value":2}]`, `{"a":[1,2,3]}`},
		{"array append", `{"a":[1]}`, `[{"op":"add","path":"/a/-","value":2}]`, `{"a":[1,2]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeDoc(t, tc.doc)
			patch, err := ParsePatch([]byte(tc.patch))
			if err != nil {
				t.Fatal(err)
			}
			got, err := patch.Apply(doc)
			if err != nil {
				t.Fatal(err)
			}
			if want := decodeDoc(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, want %#v", got, want)
			}
		})
	}
}

func TestPatchErrors(t *testing.T) {
	cases := []struct {
		patch string
		kind  PatchErrorKind
	}{
		{`{}`, PatchInvalidOperation}, {`null`, PatchInvalidOperation}, {`1`, PatchInvalidOperation},
		{``, PatchInvalidJSON}, {`[`, PatchInvalidJSON}, {`[] []`, PatchInvalidJSON},
		{`[{"op":"move","path":"/x"}]`, PatchInvalidOperation}, {`[{"op":"copy","path":"/x"}]`, PatchInvalidOperation},
		{`[{"op":"wat","path":"/x"}]`, PatchInvalidOperation}, {`[{"op":"add","path":"","value":1}]`, PatchInvalidOperation},
		{`[{"op":"add","path":"/a~2b","value":1}]`, PatchInvalidOperation}, {`[{"op":"replace","path":"/x"}]`, PatchInvalidOperation},
	}
	tooMany := "[" + strings.TrimSuffix(strings.Repeat(`{"op":"remove","path":"/x"},`, 101), ",") + "]"
	cases = append(cases, struct {
		patch string
		kind  PatchErrorKind
	}{tooMany, PatchInvalidOperation})
	for _, tc := range cases {
		_, err := ParsePatch([]byte(tc.patch))
		var patchErr *PatchError
		if err == nil || !errors.As(err, &patchErr) || patchErr.Kind != tc.kind {
			t.Errorf("patch error %q = %v", tc.patch[:min(len(tc.patch), 40)], err)
		}
	}
	patch, err := ParsePatch([]byte(`[{"op":"remove","path":"/missing"}]`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = patch.Apply(map[string]any{})
	assertPatchKind(t, err, PatchInvalidOperation)
	patch, err = ParsePatch([]byte(`[{"op":"test","path":"/x","value":1}]`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = patch.Apply(map[string]any{"x": json.Number("2")})
	assertPatchKind(t, err, PatchTestFailed)
	for _, target := range []struct {
		doc  map[string]any
		path string
	}{
		{map[string]any{}, "/x"},
		{map[string]any{"a": []any{}}, "/a/0"},
	} {
		patch, err = ParsePatch([]byte(`[{"op":"test","path":"` + target.path + `","value":null}]`))
		if err != nil {
			t.Fatal(err)
		}
		_, err = patch.Apply(target.doc)
		assertPatchKind(t, err, PatchInvalidOperation)
	}
	for _, path := range []string{"/a/01", "/a/+1"} {
		patch, err = ParsePatch([]byte(`[{"op":"remove","path":"` + path + `"}]`))
		if err != nil {
			t.Fatal(err)
		}
		_, err = patch.Apply(map[string]any{"a": []any{json.Number("1")}})
		assertPatchKind(t, err, PatchInvalidOperation)
	}
	patch, err = ParsePatch([]byte(`[{"op":"add","path":"/a","value":2},{"op":"remove","path":"/missing"}]`))
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"a": json.Number("1")}
	before := cloneValue(doc)
	if _, err = patch.Apply(doc); err == nil {
		t.Fatal("expected failed patch")
	}
	if !reflect.DeepEqual(doc, before) {
		t.Fatal("failed patch modified input")
	}
}

func TestPatchIsolationAndRepeat(t *testing.T) {
	doc := decodeDoc(t, `{"nested":{"a":1},"arr":[1]}`)
	before := cloneValue(doc)
	patch, err := ParsePatch([]byte(`[{"op":"add","path":"/new","value":{"x":[1]}}]`))
	if err != nil {
		t.Fatal(err)
	}
	first, err := patch.Apply(doc)
	if err != nil {
		t.Fatal(err)
	}
	second, err := patch.Apply(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(doc, before) {
		t.Fatal("input document was modified")
	}
	first["nested"].(map[string]any)["a"] = json.Number("9")
	first["new"].(map[string]any)["x"].([]any)[0] = json.Number("8")
	if !reflect.DeepEqual(second["new"], decodeDoc(t, `{"x":[1]}`)) {
		t.Fatal("patch value was shared")
	}
}

func TestPatchExactNumbers(t *testing.T) {
	for _, value := range []string{"1.0", "10e-1", "1e999999999"} {
		patch, err := ParsePatch([]byte(`[{"op":"test","path":"/x","value":` + value + `}]`))
		if err != nil {
			t.Fatal(err)
		}
		want := "1"
		if strings.HasPrefix(value, "1e") {
			want = value
		}
		if _, err := patch.Apply(map[string]any{"x": json.Number(want)}); err != nil {
			t.Fatal(err)
		}
	}
	patch, _ := ParsePatch([]byte(`[{"op":"test","path":"/x","value":9007199254740993}]`))
	if _, err := patch.Apply(map[string]any{"x": json.Number("9007199254740992")}); err == nil {
		t.Fatal("rounded large integer comparison")
	}
	patch, err := ParsePatch([]byte(`[{"op":"test","path":"/x","value":1e999999999}]`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := patch.Apply(map[string]any{"x": json.Number("1")}); err == nil {
		t.Fatal("huge exponent unexpectedly matched 1")
	} else {
		assertPatchKind(t, err, PatchTestFailed)
	}
}

func TestCanonicalNumberMatchesBigInt(t *testing.T) {
	cases := []string{"1e+000", "1.00e-000", "990e9999999999999999999999999999999999999999999999999999999999999999", "1.0e-1000000000000000000000000000000000000000000000000000000000000000", "1e-1000000000000000000000000000000000000000000000000000000000000000", "123.4500e-0000000000000000000000000000000000000000000000000000000000000001", "1e-9999999999999999999999999999999999999999999999999999999999999999", "1e+9999999999999999999999999999999999999999999999999999999999999999"}
	for _, value := range cases {
		if got, want := CanonicalNumber(json.Number(value)), oldCanonicalNumber(json.Number(value)); got != want {
			t.Errorf("CanonicalNumber(%q) = %q, want %q", value, got, want)
		}
	}
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 500; i++ {
		digits := 60 + rng.Intn(21)
		exponent := make([]byte, digits)
		for j := range exponent {
			exponent[j] = byte('0' + rng.Intn(10))
		}
		exponent[0] = byte('1' + rng.Intn(9))
		if rng.Intn(2) == 0 {
			exponent = append([]byte{'-'}, exponent...)
		} else if rng.Intn(2) == 0 {
			exponent = append([]byte{'+'}, exponent...)
		}
		mantissa := []string{"1", "99", "100.0", "0.0001", "123456789012345678901234567890.000000000000000000000000000000"}[rng.Intn(5)]
		value := json.Number(mantissa + "e" + string(exponent))
		if got, want := CanonicalNumber(value), oldCanonicalNumber(value); got != want {
			t.Fatalf("CanonicalNumber(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestCanonicalNumberHugeExponent(t *testing.T) {
	value := json.Number("990e" + strings.Repeat("9", 5_000_000))
	start := time.Now()
	got := CanonicalNumber(value)
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("5 million digit exponent took %v", elapsed)
	}
	if !strings.HasSuffix(got.String(), "e1"+strings.Repeat("0", 5_000_000)) {
		index := strings.Index(got.String(), "e")
		t.Fatalf("unexpected canonical suffix: %q", got.String()[index:index+20])
	}
}

func oldCanonicalNumber(number json.Number) json.Number {
	mantissa, exponent, _ := strings.Cut(strings.ToLower(number.String()), "e")
	mantissa, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	power := new(big.Int)
	if exponent != "" {
		power.SetString(exponent, 10)
	}
	power.Add(power, big.NewInt(int64(len(digits)-len(trimmed)-len(fraction))))
	if negative {
		trimmed = "-" + trimmed
	}
	return json.Number(trimmed + "e" + power.String())
}

func TestPatchAdditionalCases(t *testing.T) {
	cases := []struct{ name, doc, patch, want string }{
		{"nested member", `{"a":{"b":1}}`, `[{"op":"replace","path":"/a/b","value":2}]`, `{"a":{"b":2}}`},
		{"array remove", `{"a":[1,2,3]}`, `[{"op":"remove","path":"/a/1"}]`, `{"a":[1,3]}`},
		{"array replace", `{"a":[1,2]}`, `[{"op":"replace","path":"/a/1","value":3}]`, `{"a":[1,3]}`},
		{"append array", `{"a":[1]}`, `[{"op":"add","path":"/a/-","value":[2]}]`, `{"a":[1,[2]]}`},
		{"tilde ordering", `{"~1":1}`, `[{"op":"replace","path":"/~01","value":2}]`, `{"~1":2}`},
		{"tilde zero", `{}`, `[{"op":"add","path":"/~0","value":1}]`, `{"~":1}`},
		{"tilde one", `{}`, `[{"op":"add","path":"/~1","value":1}]`, `{"/":1}`},
		{"empty key", `{}`, `[{"op":"add","path":"/","value":1}]`, `{"":1}`},
		{"null value", `{}`, `[{"op":"add","path":"/a","value":null}]`, `{"a":null}`},
		{"nested lists", `{"a":[[]]}`, `[{"op":"add","path":"/a/0/-","value":1}]`, `{"a":[[1]]}`},
		{"index at length", `{"a":[1]}`, `[{"op":"add","path":"/a/1","value":2}]`, `{"a":[1,2]}`},
		{"unknown member ignored", `{}`, `[{"op":"add","path":"/a","value":1,"extra":true}]`, `{"a":1}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			patch, err := ParsePatch([]byte(tc.patch))
			if err != nil {
				t.Fatal(err)
			}
			got, err := patch.Apply(decodeDoc(t, tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			if want := decodeDoc(t, tc.want); !reflect.DeepEqual(got, want) {
				t.Fatalf("got %#v, want %#v", got, want)
			}
		})
	}
	for _, tc := range []struct {
		patch string
		kind  PatchErrorKind
	}{
		{`[{"op":"add","path":"/a/3","value":0}]`, PatchInvalidOperation},
		{`[{"op":"remove","path":"/a/-"}]`, PatchInvalidOperation},
		{`[{"op":"replace","path":"/a/-","value":1}]`, PatchInvalidOperation},
		{`[{"op":"test","path":"/a/-","value":1}]`, PatchInvalidOperation},
		{`[{"op":"add","path":"/a/b/c","value":1}]`, PatchInvalidOperation},
		{`[{"op":"test","path":"/a","value":"1"}]`, PatchTestFailed},
	} {
		patch, err := ParsePatch([]byte(tc.patch))
		if err != nil {
			t.Fatal(err)
		}
		_, err = patch.Apply(map[string]any{"a": []any{json.Number("1"), json.Number("2")}})
		assertPatchKind(t, err, tc.kind)
	}
	patches := strings.TrimSuffix(strings.Repeat(`{"op":"add","path":"/items/-","value":1},`, 100), ",")
	patch, err := ParsePatch([]byte("[" + patches + "]"))
	if err != nil {
		t.Fatalf("100 operations were refused: %v", err)
	}
	got, err := patch.Apply(map[string]any{"items": []any{}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got["items"].([]any)) != 100 {
		t.Fatalf("got %d items, want 100", len(got["items"].([]any)))
	}
	patches = strings.TrimSuffix(strings.Repeat(`{"op":"add","path":"/items/-","value":1},`, 101), ",")
	if _, err := ParsePatch([]byte("[" + patches + "]")); err == nil {
		t.Fatal("101 operations were accepted")
	} else {
		assertPatchKind(t, err, PatchInvalidOperation)
	}
	invalidAfterLimit := "[" + strings.TrimSuffix(strings.Repeat(`{"op":"remove","path":"/x"},`, 101), ",") + ",]"
	if _, err := ParsePatch([]byte(invalidAfterLimit)); err == nil {
		t.Fatal("invalid JSON after operation 101 was accepted")
	} else {
		assertPatchKind(t, err, PatchInvalidJSON)
	}
}

func TestPatchDepthLimit(t *testing.T) {
	for _, depth := range []int{maxDocumentDepth, maxDocumentDepth + 1} {
		doc := map[string]any{}
		current := doc
		for i := 1; i < depth; i++ {
			next := map[string]any{}
			current["x"] = next
			current = next
		}
		current["leaf"] = true
		patch, err := ParsePatch([]byte(`[{"op":"add","path":"/ready","value":true}]`))
		if err != nil {
			t.Fatal(err)
		}
		got, err := patch.Apply(doc)
		if depth == maxDocumentDepth {
			if err != nil {
				t.Fatalf("depth %d refused: %v", depth, err)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("decode depth %d: %v", depth, err)
			}
		} else {
			assertPatchKind(t, err, PatchInvalidOperation)
		}
	}

	base := map[string]any{}
	current := base
	for i := 1; i < maxDocumentDepth-1; i++ {
		next := map[string]any{}
		current["x"] = next
		current = next
	}
	atLimitPath := "/" + strings.TrimSuffix(strings.Repeat("x/", maxDocumentDepth-2), "/")
	firstPatch, err := ParsePatch([]byte(`[{"op":"add","path":"` + atLimitPath + `/x","value":{}}]`))
	if err != nil {
		t.Fatal(err)
	}
	atLimit, err := firstPatch.Apply(base)
	if err != nil {
		t.Fatalf("first Apply at depth limit: %v", err)
	}
	secondPatch, err := ParsePatch([]byte(`[{"op":"add","path":"` + atLimitPath + `/x/x","value":{}}]`))
	if err != nil {
		t.Fatal(err)
	}
	_, err = secondPatch.Apply(atLimit)
	assertPatchKind(t, err, PatchInvalidOperation)
}

func FuzzPatch(f *testing.F) {
	f.Add([]byte(`[{"op":"add","path":"/x","value":[1]}]`), []byte(`{"a":1}`))
	f.Add([]byte(`not json`), []byte(`{}`))
	f.Fuzz(func(t *testing.T, raw, input []byte) {
		var doc map[string]any
		dec := json.NewDecoder(strings.NewReader(string(input)))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil || doc == nil {
			doc = map[string]any{}
		}
		before := cloneValue(doc)
		patch, err := ParsePatch(raw)
		if err == nil {
			first, firstErr := patch.Apply(doc)
			second, secondErr := patch.Apply(doc)
			if (firstErr == nil) != (secondErr == nil) || (firstErr == nil && !reflect.DeepEqual(first, second)) {
				t.Fatal("repeated Apply results differ")
			}
			if firstErr == nil {
				mutateContainers(first)
				third, thirdErr := patch.Apply(doc)
				if (secondErr == nil) != (thirdErr == nil) || (secondErr == nil && !reflect.DeepEqual(second, third)) {
					t.Fatal("mutating first result changed later Apply result")
				}
			}
		}
		if !reflect.DeepEqual(doc, before) {
			t.Fatal("input document was modified")
		}
	})
}

func mutateContainers(value any) {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			switch child.(type) {
			case map[string]any, []any:
				mutateContainers(child)
			default:
				node[key] = "mutated"
			}
		}
	case []any:
		for i, child := range node {
			switch child.(type) {
			case map[string]any, []any:
				mutateContainers(child)
			default:
				node[i] = "mutated"
			}
		}
	}
}

func decodeDoc(t *testing.T, raw string) map[string]any {
	t.Helper()
	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func assertPatchKind(t *testing.T, err error, kind PatchErrorKind) {
	t.Helper()
	var patchErr *PatchError
	if !errors.As(err, &patchErr) || patchErr.Kind != kind {
		t.Fatalf("got %v, want %s", err, kind)
	}
}
