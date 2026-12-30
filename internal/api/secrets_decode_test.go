package api

import (
	"encoding/json"
	"testing"
)

func TestValidSurrogates(t *testing.T) {
	for raw, want := range map[string]bool{
		`"plain"`:                     true,
		`"\\ud800"`:                   true,
		`"\ud83d\ude00"`:              true,
		`"\ufffd \u00e0"`:             true,
		`"\ud800"`:                    false,
		`"\udc00"`:                    false,
		`"\ude00\ud83d"`:              false,
		`"\ud83d\u0041"`:              false,
		`"\ud83dabcdefgh"`:            false,
		`"\ufffd\ud800"`:              false,
		`"\ud83d\\ude00"`:             false,
		`"\ud83d\ude00\ud83d\ude00x"`: true,
	} {
		if !json.Valid([]byte(raw)) {
			t.Fatalf("invalid test case %s", raw)
		}
		if got := validSurrogates([]byte(raw)); got != want {
			t.Errorf("%s = %t, want %t", raw, got, want)
		}
	}
}
