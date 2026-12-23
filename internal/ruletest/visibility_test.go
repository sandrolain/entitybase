package ruletest

import (
	"context"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestWritesRequireReadVisibility(t *testing.T) {
	entity, err := registry.Parse([]byte(`{"name":"note","schema":{"type":"object","properties":{"owner":{"type":"string"}}},
	"rules":{"read":"owner = $auth.sub","update":"owner != \"\"","delete":"owner != \"\""},
	"tests":[{"as":{"sub":"bob"},"record":{"owner":"ann"},"expect":{"update":false,"delete":false}},
	         {"as":{"sub":"ann"},"record":{"owner":"ann"},"expect":{"update":true,"delete":true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %+v", failures)
	}
}
