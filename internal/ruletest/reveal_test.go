package ruletest

import (
	"context"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestRunRevealRequiresReadAndEvaluatesRule(t *testing.T) {
	entity, err := registry.Parse([]byte(`{"name":"items","secrets":{"password":{}},"rules":{"read":"public","reveal":"owner = $auth.sub"},"tests":[{"name":"match","as":{"sub":"anna"},"record":{"owner":"anna"},"expect":{"reveal":true}},{"name":"mismatch","as":{"sub":"anna"},"record":{"owner":"bob"},"expect":{"reveal":false}}],"schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %#v", failures)
	}
}

func TestParseRejectsRevealExpectationWithoutSecrets(t *testing.T) {
	_, err := registry.Parse([]byte(`{"name":"items","tests":[{"as":{"sub":"anna"},"record":{"owner":"anna"},"expect":{"reveal":false}}],"schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`))
	if err == nil {
		t.Fatal("expected reveal expectation without secrets to be rejected")
	}
}

func TestRevealRequiresRead(t *testing.T) {
	entity, err := registry.Parse([]byte(`{"name":"items","secrets":{"password":{}},"rules":{"reveal":"owner = $auth.sub"},"tests":[{"as":{"sub":"anna"},"record":{"owner":"anna"},"expect":{"reveal":false}}],"schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Fatalf("unexpected failures: %#v", failures)
	}
}
