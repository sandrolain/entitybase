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

func TestRunRelatedRecordsRespectTenantAndMissingReference(t *testing.T) {
	project, err := registry.Parse([]byte(`{"name":"projects","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}},"title":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	orders, err := registry.Parse([]byte(`{"name":"orders","schema":{"type":"object","properties":{"project_id":{"type":"string"}}},"relations":{"project_id":{"entity":"projects","kind":"one"}},"rules":{"read":"project_id.members contains $auth.sub"},"tests":[{"name":"same tenant","as":{"sub":"anna","tenant":"t1"},"record":{"project_id":"p1"},"related":{"project_id":{"members":["anna"],"title":3}},"expect":{"read":true}},{"name":"other tenant","as":{"sub":"anna","tenant":"t1"},"record_tenant":"t2","record":{"project_id":"p1"},"related":{"project_id":{"members":["anna"]}},"expect":{"read":false}},{"name":"missing related","as":{"sub":"anna","tenant":"t1"},"record":{"project_id":"p1"},"expect":{"read":false}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), orders, true, project, orders)
	if err != nil || len(failures) != 0 {
		t.Fatalf("failures: %+v, error: %v", failures, err)
	}
}

func TestRunUpdateKeepsRelatedRecordReference(t *testing.T) {
	project, err := registry.Parse([]byte(`{"name":"projects","schema":{"type":"object","properties":{"members":{"type":"array","items":{"type":"string"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	orders, err := registry.Parse([]byte(`{"name":"orders","schema":{"type":"object","properties":{"project_id":{"type":"string"},"title":{"type":"string"}}},"relations":{"project_id":{"entity":"projects","kind":"one"}},"rules":{"read":"project_id.members contains $auth.sub","update":"project_id.members contains $auth.sub"},"tests":[{"as":{"sub":"anna"},"record":{"project_id":"temporary","title":"before"},"related":{"project_id":{"members":["anna"]}},"changes":{"title":"after"},"expect":{"update":true}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), orders, false, project, orders)
	if err != nil || len(failures) != 0 {
		t.Fatalf("failures: %+v, error: %v", failures, err)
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

func TestRunRestoreUsesDeletedRootRules(t *testing.T) {
	project, err := registry.Parse([]byte(`{"name":"projects","schema":{"type":"object","properties":{"owner":{"type":"string"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, rule string
	}{
		{"delete fallback", `"delete":"project.owner = $auth.sub"`},
		{"explicit override", `"delete":"$auth.sub = \"bob\"","restore":"project.owner = $auth.sub"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entity, err := registry.Parse([]byte(`{
				"name":"orders","trash":{},
				"schema":{"type":"object","properties":{"project":{"type":"string"}}},
				"relations":{"project":{"entity":"projects","kind":"one"}},
				"rules":{` + tc.rule + `},
				"tests":[
					{"name":"root match","as":{"sub":"alice","tenant":"a"},"record":{"project":"p"},"related":{"project":{"owner":"alice"}},"expect":{"restore":true}},
					{"name":"other user","as":{"sub":"bob","tenant":"a"},"record":{"project":"p"},"related":{"project":{"owner":"alice"}},"expect":{"restore":false}},
					{"name":"other tenant","as":{"sub":"alice","tenant":"b"},"record_tenant":"a","record":{"project":"p"},"related":{"project":{"owner":"alice"}},"expect":{"restore":false}},
					{"name":"missing target","as":{"sub":"alice","tenant":"a"},"record":{"project":"p"},"expect":{"restore":false}},
					{"name":"mismatch","as":{"sub":"bob","tenant":"a"},"record":{"project":"p"},"expect":{"restore":true}}
				]
			}`))
			if err != nil {
				t.Fatal(err)
			}
			failures, err := Run(t.Context(), entity, true, project)
			if err != nil || len(failures) != 1 || failures[0].Test != "mismatch" || failures[0].Operation != "restore" {
				t.Fatalf("restore tests: %+v, %v", failures, err)
			}
		})
	}
}

func TestRunAllowsRepeatedUniqueValues(t *testing.T) {
	definition := `{"name":"customers","schema":{"type":"object","properties":{"email":{"type":"string"}}},"unique":[["email"]],"rules":{"read":"$auth.roles contains \"staff\"","create":"$auth.roles contains \"staff\"","update":"$auth.roles contains \"staff\"","delete":"$auth.roles contains \"staff\""},"tests":[{"name":"staff","as":{"sub":"anna","roles":["staff"]},"record":{"email":"a@example.com"},"expect":{"read":true,"create":true,"update":true,"delete":true}},{"name":"others","as":{"sub":"luca"},"record":{"email":"a@example.com"},"expect":{"read":false,"create":false}}]}`
	entity, err := registry.Parse([]byte(definition))
	if err != nil {
		t.Fatal(err)
	}
	failures, err := Run(context.Background(), entity, false)
	if err != nil || len(failures) != 0 {
		t.Fatalf("failures: %+v, error: %v", failures, err)
	}
}
