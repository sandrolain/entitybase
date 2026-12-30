package benchdata

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestGeneratedRecords(t *testing.T) {
	a, b := Generate(200), Generate(200)
	if len(a) != len(b) {
		t.Fatalf("record counts differ: %d != %d", len(a), len(b))
	}
	definition, err := registry.Parse([]byte(Entity))
	if err != nil {
		t.Fatal(err)
	}
	canonical := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	seen := make(map[string]bool, len(a))
	wordMatches, substringMatches, ownerMatches := 0, 0, 0
	for i := range a {
		if a[i].ID != b[i].ID || !bytes.Equal(a[i].Data, b[i].Data) {
			t.Fatalf("record %d differs across runs", i)
		}
		if !canonical.MatchString(a[i].ID) || seen[a[i].ID] {
			t.Fatalf("record %d has invalid or duplicate UUIDv7 id %q", i, a[i].ID)
		}
		seen[a[i].ID] = true
		var doc map[string]any
		if err := json.Unmarshal(a[i].Data, &doc); err != nil {
			t.Fatal(err)
		}
		if violations := definition.Validate(doc); len(violations) != 0 {
			t.Fatalf("record %d violates definition: %+v", i, violations)
		}
		if doc["owner"] == SearchOwner {
			ownerMatches++
		}
		text := doc["title"].(string) + " " + doc["body"].(string)
		for _, token := range strings.Fields(text) {
			if token == SearchWord {
				wordMatches++
				break
			}
		}
		if strings.Contains(text, SearchSubstring) {
			substringMatches++
		}
	}
	if wordMatches != 2 || substringMatches != 2 || ownerMatches != 20 {
		t.Fatalf("selectivity: word=%d substring=%d owner=%d; want 2, 2, 20", wordMatches, substringMatches, ownerMatches)
	}
	if definition.Name != "bench_items" || len(definition.Indexes) < 1 || len(definition.Search) != 2 {
		t.Fatalf("unexpected compiled definition: %+v", definition.Definition)
	}
	if !strings.Contains(Entity, "\n") {
		t.Fatal("Entity definition should be readable multi-line JSON")
	}
}
