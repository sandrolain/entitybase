package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const relatedOrders = `{
  "name":"orders",
  "schema":{"type":"object","properties":{"customer":{"type":"string"},"note":{"type":"string"}}},
  "relations":{"customer":{"entity":"customers","kind":"one"}},
  "rules":{
    "read":"customer.owner = $auth.sub",
    "create":"customer.owner = $auth.sub",
    "update":"customer.owner = $auth.sub && $old.customer = customer",
    "delete":"customer.owner = $auth.sub"
  }
}`

func TestRelatedRulesAcrossRecordOperations(t *testing.T) {
	f := setup(t, true)
	f.req(t, f.admin, "admin", "POST", "/_admin/v1/apply", "["+relatedOrders+","+customerDefinition+"]", "", 200)
	customer := f.req(t, f.data, "owner", "POST", customers, "{}", "", 201).Header().Get("Location")
	id := strings.TrimPrefix(customer, customers+"/")
	body := fmt.Sprintf(`{"customer":%q,"note":"initial"}`, id)
	order := f.req(t, f.data, "owner", "POST", base, body, "", 201).Header().Get("Location")
	f.req(t, f.data, "other", "POST", base, body, "", 422)
	f.req(t, f.data, "otherTenant", "POST", base, body, "", 422)
	f.req(t, f.data, "owner", "POST", base, `{"customer":"absent"}`, "", 422)

	checkPage(t, f.req(t, f.data, "owner", "GET", base+"?count=true", "", "", 200), 1)
	checkPage(t, f.req(t, f.data, "other", "POST", base+"/query", `{"count":true}`, "", 200), 0)
	f.req(t, f.data, "owner", "POST", base+"/query", `{"filter":{"field":"customer.owner","op":"eq","value":"owner"}}`, "", 400)
	f.req(t, f.data, "other", "GET", order, "", "", 404)
	f.req(t, f.data, "owner", "PATCH", order, `{"note":"changed"}`, "", 200)
	f.req(t, f.data, "owner", "PATCH", order, `{"customer":"absent"}`, "", 422)

	const invoices = "/api/v1/entities/invoices"
	f.publish(t, `{"name":"invoices","schema":{"type":"object","properties":{"order":{"type":"string"}}},"relations":{"order":{"entity":"orders","kind":"one","onDelete":"cascade"}},"rules":{"create":"order != null"}}`, 201)
	invoice := fmt.Sprintf(`{"order":%q}`, strings.TrimPrefix(order, base+"/"))
	f.req(t, f.data, "other", "POST", invoices, invoice, "", 422)
	f.req(t, f.data, "owner", "POST", invoices, invoice, "", 201)

	next := strings.Replace(customerDefinition, `"owner":{"type":"string"}`, `"owner":{"type":"string"},"label":{"type":"string"}`, 1)
	f.req(t, f.admin, "admin", "PUT", adminBase+"/customers", next, "", 200)
	newCustomer := f.req(t, f.data, "owner", "POST", customers, `{"label":"version two"}`, "", 201).Header().Get("Location")
	newOrder := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q}`, strings.TrimPrefix(newCustomer, customers+"/")), "", 201).Header().Get("Location")
	f.req(t, f.data, "owner", "GET", newOrder, "", "", 200)
	f.req(t, f.data, "owner", "GET", order, "", "", 200)
	f.req(t, f.data, "owner", "POST", invoices, invoice, "", 201)
	f.req(t, f.data, "other", "DELETE", order, "", "", 404)
	f.req(t, f.data, "owner", "DELETE", order, "", "", 204)
	entry, ok := f.catalog.Get("orders")
	if !ok || entry.Version.Version != 1 {
		t.Fatalf("source version changed: %+v", entry.Version)
	}
}

func TestRelatedRulePublicationCompatibility(t *testing.T) {
	f := setup(t, true)
	f.publish(t, relatedOrders, 422)
	f.publish(t, customerDefinition, 201)
	for _, invalid := range []string{
		strings.ReplaceAll(relatedOrders, "customer.owner", "customer.missing"),
		strings.ReplaceAll(relatedOrders, "customer.owner = $auth.sub", "customer.owner = 1"),
		strings.ReplaceAll(relatedOrders, "customer.owner = $auth.sub", "customer.owner contains $auth.sub"),
		strings.ReplaceAll(relatedOrders, "customer.owner", "note.owner"),
		strings.ReplaceAll(strings.ReplaceAll(relatedOrders, `"customer":{"type":"string"}`, `"customer":{"type":"array","items":{"type":"string"}}`), `"kind":"one"`, `"kind":"many"`),
	} {
		f.publish(t, invalid, 422)
	}
	f.publish(t, relatedOrders, 201)
	const remove = `{"name":"customers","schema":{"type":"object","properties":{}}}`
	const retype = `{"name":"customers","schema":{"type":"object","properties":{"owner":{"type":"integer"}}}}`
	for _, target := range []string{remove, retype} {
		f.req(t, f.admin, "admin", "PUT", adminBase+"/customers?force=true", target, "", 422)
		entry, _ := f.catalog.Get("customers")
		if entry.Version.Version != 1 {
			t.Fatalf("rejected publication committed version %d", entry.Version.Version)
		}
	}
	const withoutHop = `{"name":"orders","schema":{"type":"object","properties":{"customer":{"type":"string"}}},"relations":{"customer":{"entity":"customers","kind":"one"}}}`
	f.req(t, f.admin, "admin", "POST", "/_admin/v1/apply?force=true", "["+retype+","+withoutHop+"]", "", 200)
}

func TestMutationReadRuleRecheckedInWriteTransaction(t *testing.T) {
	for _, method := range []string{"PATCH", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			f := setup(t, true)
			f.publish(t, customerDefinition, 201)
			def := strings.Replace(relatedOrders, `"update":"customer.owner = $auth.sub && $old.customer = customer"`, `"update":"note != null"`, 1)
			def = strings.Replace(def, `"delete":"customer.owner = $auth.sub"`, `"delete":"note != null"`, 1)
			f.publish(t, def, 201)
			customer := f.req(t, f.data, "owner", "POST", customers, `{}`, "", 201).Header().Get("Location")
			id := strings.TrimPrefix(customer, customers+"/")
			order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q,"note":"initial"}`, id), "", 201).Header().Get("Location")
			f.req(t, f.data, "owner", "GET", order, "", "", 200)
			f.catalog.Store = correctionStore{Store: f.db, beforeTx: func(context.Context) error {
				replaceExpandData(t, f, "customers", id, `{"owner":"bob"}`, 0)
				return nil
			}}
			f.req(t, f.data, "owner", method, order, `{"note":"changed"}`, "", 404)
			rec, err := f.db.GetRecord(context.Background(), "orders", strings.TrimPrefix(order, base+"/"))
			if err != nil || rec.Revision != 1 {
				t.Fatalf("mutation changed the invisible record: %+v, %v", rec, err)
			}
		})
	}
}

func TestProposedRelatedRuleRequiresVisibleReference(t *testing.T) {
	f := setup(t, true)
	f.publish(t, customerDefinition, 201)
	f.publish(t, relatedOrders, 201)
	owner := f.req(t, f.data, "owner", "POST", customers, `{}`, "", 201).Header().Get("Location")
	order := f.req(t, f.data, "owner", "POST", base, fmt.Sprintf(`{"customer":%q}`, strings.TrimPrefix(owner, customers+"/")), "", 201).Header().Get("Location")
	hidden := f.req(t, f.data, "other", "POST", customers, `{}`, "", 201).Header().Get("Location")
	for _, method := range []string{"POST", "PUT", "PATCH"} {
		t.Run(method, func(t *testing.T) {
			path := base
			switch method {
			case "PUT":
				path = putPath(t)
			case "PATCH":
				path = order
			}
			resp := func(id string) string {
				t.Helper()
				return f.req(t, f.data, "owner", method, path, fmt.Sprintf(`{"customer":%q}`, id), "", 422).Body.String()
			}
			if resp(strings.TrimPrefix(hidden, customers+"/")) != resp("missing") {
				t.Fatal("response distinguishes an unreadable reference from a missing one")
			}
		})
	}
}
