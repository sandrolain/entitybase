package ruletest

import (
	"context"
	"testing"

	"github.com/sandrolain/entitybase/internal/registry"
)

func TestRunUsesRulesOldNewAndTenant(t *testing.T) {
	definition := `{"name":"orders","schema":{"type":"object","required":["owner","state"],"properties":{"owner":{"type":"string"},"state":{"type":"string"}}},"rules":{"read":"owner = $auth.sub","create":"$auth.roles contains \"writer\"","update":"$old.state = \"draft\" && state != \"blocked\"","delete":"state = \"draft\""},"tests":[{"name":"success","as":{"sub":"alice","roles":["writer"],"tenant":"one"},"record":{"owner":"alice","state":"draft"},"changes":{"state":"done"},"expect":{"read":true,"create":true,"update":true,"delete":true}},{"name":"new state rejected","as":{"sub":"alice","roles":["writer"],"tenant":"one"},"record":{"owner":"alice","state":"draft"},"changes":{"state":"blocked"},"expect":{"update":false}},{"name":"other tenant","as":{"sub":"alice","roles":["writer"],"tenant":"one"},"record_tenant":"two","record":{"owner":"alice","state":"draft"},"expect":{"read":false,"create":true,"delete":false}},{"name":"anonymous protected","as":null,"record":{"owner":"alice","state":"draft"},"expect":{"read":false,"create":false,"update":false,"delete":false}}]}`
	entity, err := registry.Parse([]byte(definition))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 0 {
		t.Fatalf("failures: %#v", failures)
	}
}

func TestRunReportsMismatch(t *testing.T) {
	entity, err := registry.Parse([]byte(`{"name":"items","schema":{"type":"object","properties":{"owner":{"type":"string"}}},"rules":{"read":"owner = $auth.sub"},"tests":[{"name":"broken","as":{"sub":"alice"},"record":{"owner":"bob"},"expect":{"read":true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(failures) != 1 || failures[0].Entity != "items" || failures[0].Test != "broken" || failures[0].Operation != "read" || !failures[0].Expected || failures[0].Got {
		t.Fatalf("failures: %#v", failures)
	}
}

func TestRunUsesCreateAndPatchValidation(t *testing.T) {
	entity, err := registry.Parse([]byte(`{
        "name":"items",
        "schema":{"type":"object","required":["owner","number"],"properties":{
            "owner":{"type":"string","readOnly":true},
            "number":{"type":"integer"},"nested":{"type":"object","required":["b"],"properties":{"a":{"type":"integer"},"b":{"type":"integer"},"c":{"type":"integer"}}}
        }},
        "defaults":{"owner":"$auth.sub","number":9007199254740993},
        "rules":{"create":"owner = $auth.sub && number = 9007199254740993","read":"owner = $auth.sub","update":"number = 9007199254740993 && $old.number = number"},
        "tests":[
            {"name":"defaults","as":{"sub":"alice"},"record":{},"expect":{"create":true}},
            {"name":"readonly input","as":{"sub":"alice"},"record":{"owner":"alice","number":9007199254740993},"expect":{"create":false}},
            {"name":"invalid input","as":{"sub":"alice"},"record":{"number":"bad"},"expect":{"create":false}},
            {"name":"readonly patch","as":{"sub":"alice"},"record":{"owner":"alice","number":9007199254740993},"changes":{"owner":"alice"},"expect":{"update":false}},
            {"name":"invalid patch","as":{"sub":"alice"},"record":{"owner":"alice","number":9007199254740993},"changes":{"number":null},"expect":{"update":false}},
            {"name":"precise merge","as":{"sub":"alice"},"record":{"owner":"alice","number":9007199254740993,"nested":{"a":1,"b":2}},"changes":{"nested":{"a":null,"c":3}},"expect":{"update":true}}
        ]
    }`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil || len(failures) != 0 {
		t.Fatalf("failures: %+v, error: %v", failures, err)
	}
}
