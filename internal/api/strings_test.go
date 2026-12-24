package api_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestStringAndNestedFilters(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"places","schema":{"type":"object","properties":{"title":{"type":"string"},"plain":{"type":"string"},"address":{"type":"object","properties":{"city":{"type":"string"}}}}},"indexes":["title",{"fields":["title"],"fold":true},"address.city"],"rules":{"read":"public","create":"public"}}`, 201)
	for _, body := range []string{`{"title":"\u00c8 Citt\u00e0","address":{"city":"Roma"}}`, `{"title":"100% vero","address":{"city":"Milano"}}`, `{"title":"1000"}`} {
		f.req(t, f.data, "owner", "POST", "/api/v1/entities/places", body, "application/json", 201)
	}
	list := func(filter string, status int) string {
		return f.req(t, f.data, "owner", "GET", "/api/v1/entities/places?filter="+url.QueryEscape(filter), "", "", status).Body.String()
	}
	for filter, want := range map[string]int{
		`{"field":"title","op":"ieq","value":"\u00e8 CITT\u00c0"}`: 1,
		`{"field":"title","op":"iprefix","value":"\u00e8 c"}`:      1,
		`{"field":"title","op":"prefix","value":"100%"}`:           1,
		`{"field":"title","op":"prefix","value":"100"}`:            2,
		`{"field":"address.city","op":"eq","value":"Roma"}`:        1,
	} {
		if got := strings.Count(list(filter, 200), `"id"`); got != want {
			t.Errorf("%s: got %d records, want %d", filter, got, want)
		}
	}
	list(`{"field":"plain","op":"ieq","value":"x"}`, 400)
	list(`{"field":"title","op":"prefix","value":""}`, 400)
	list(`{"field":"address.zip","op":"eq","value":"x"}`, 400)
}

func TestNullableNestedObjectFilters(t *testing.T) {
	f := setup(t, false)
	f.publish(t, `{"name":"nullable_profiles","indexes":["profile.name"],"schema":{"type":"object","properties":{"profile":{"type":["object","null"],"properties":{"name":{"type":"string"}}}}},"rules":{"read":"public","create":"public"}}`, 201)
	for _, body := range []string{`{"profile":{"name":"Ada"}}`, `{"profile":null}`, `{}`} {
		f.req(t, f.data, "owner", "POST", "/api/v1/entities/nullable_profiles", body, "application/json", 201)
	}
	filter := `{"field":"profile.name","op":"eq","value":"Ada"}`
	result := f.req(t, f.data, "owner", "GET", "/api/v1/entities/nullable_profiles?filter="+url.QueryEscape(filter), "", "", 200)
	if got := strings.Count(result.Body.String(), `"id"`); got != 1 {
		t.Fatalf("matching records=%d body=%s", got, result.Body)
	}
}
