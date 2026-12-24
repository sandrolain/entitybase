package registry

import (
	"fmt"
	"testing"
	"time"
)

func TestTrashDefinition(t *testing.T) {
	for _, tc := range []struct {
		trash string
		want  time.Duration
	}{
		{`{}`, 30 * 24 * time.Hour},
		{`{"retention":"2d"}`, 48 * time.Hour},
		{`{"retention":"1h30m"}`, 90 * time.Minute},
		{`{"retention":"0d"}`, 0},
		{`{"retention":"-1h"}`, 0},
		{`{"retention":"99999999999d"}`, 0},
		{`{"retention":""}`, 0},
		{`{"retention":null}`, 0},
		{`{"unexpected":"1d"}`, 0},
		{`null`, 0},
	} {
		t.Run(tc.trash, func(t *testing.T) {
			e, err := Parse([]byte(fmt.Sprintf(`{"name":"items","schema":{"type":"object","properties":{}},"trash":%s,"rules":{"restore":"public"}}`, tc.trash)))
			if tc.want == 0 {
				if err == nil {
					t.Fatal("invalid retention accepted")
				}
				return
			}
			if err != nil || e.Trash.Duration != tc.want {
				t.Fatalf("definition=%+v err=%v", e, err)
			}
			if _, public, defined := e.Rule("restore"); !public || !defined {
				t.Fatal("restore rule not compiled")
			}
		})
	}
}
