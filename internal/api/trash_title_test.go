package api

import (
	"strings"
	"testing"
)

func TestTrashTitleScalarFormatting(t *testing.T) {
	for _, tc := range []struct {
		name, data, want string
	}{
		{"trim and replace controls", `{"title":"  alpha\nbeta  "}`, "alpha beta"},
		{"integer precision", `{"title":123456789012345678901234567890}`, "123456789012345678901234567890"},
		{"boolean", `{"title":false}`, "false"},
		{"null", `{"title":null}`, ""},
		{"empty", `{"title":"  "}`, ""},
		{"array", `{"title":["x"]}`, ""},
		{"object", `{"title":{"value":"x"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := trashTitle([]byte(tc.data), "title"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	long := strings.Repeat("界", 205)
	if got := trashTitle([]byte(`{"title":"`+long+`"}`), "title"); got != strings.Repeat("界", 200) {
		t.Fatalf("multi-byte title length/content mismatch: %d runes", len([]rune(got)))
	}
}
