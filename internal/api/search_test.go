package api_test

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type searchPage struct {
	Items []struct {
		ID   string         `json:"id"`
		Data map[string]any `json:"data"`
	} `json:"items"`
	Next  string `json:"next_cursor"`
	Total *int   `json:"total"`
}

func (f fixture) search(t *testing.T, user, query string, want int) (titles []string, page searchPage) {
	t.Helper()
	w := f.req(t, f.data, user, "GET", "/api/v1/entities/books?"+query, "", "", want)
	if want == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
	}
	for _, item := range page.Items {
		title, _ := item.Data["title"].(string)
		titles = append(titles, title)
	}
	slices.Sort(titles)
	return titles, page
}

func TestTextSearch(t *testing.T) {
	f := setup(t, false)
	definition := `{"name":"books","trash":{},"schema":{"type":"object","properties":{"title":{"type":"string"},"owner":{"type":"string","readOnly":true},"info":{"type":"object","properties":{"note":{"type":"string"}}}}},"defaults":{"owner":"$auth.sub"},%s"rules":{"read":"owner = $auth.sub","create":"owner = $auth.sub","update":"owner = $auth.sub","delete":"owner = $auth.sub"}}`
	plain := strings.Replace(definition, "%s", "", 1)
	searchable := strings.Replace(definition, "%s", `"search":["title","info.note"],`, 1)
	f.publish(t, plain, 201)
	create := func(user, body string) string {
		w := f.req(t, f.data, user, "POST", "/api/v1/entities/books", body, "", 201)
		return w.Header().Get("Location")
	}
	first := create("owner", `{"title":"\u00c8lite cucina","info":{"note":"ricette di montagna"}}`)
	create("owner", `{"title":"Guida \"rapida\" OR NOT","info":{"note":"elite"}}`)
	create("other", `{"title":"\u00c8lite segreta"}`)
	f.search(t, "owner", "search=elite", 400) // Not searchable yet.
	f.req(t, f.admin, "admin", "PUT", adminBase+"/books", searchable, "", 200)

	check := func(query string, want ...string) {
		t.Helper()
		got, _ := f.search(t, "owner", query, 200)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %q want %q", query, got, want)
		}
	}
	elite, guide := "\u00c8lite cucina", `Guida "rapida" OR NOT`
	check("search=elite", elite, guide) // Existing records, without accents.
	check("search=ricette+montagna", elite)
	check("search=mont")
	check("search=ontag&match=substring", elite)
	check("search="+url.QueryEscape(`"rapida" OR NOT`), guide)
	check("search=" + url.QueryEscape(`cucina OR elite`))
	check("search=" + url.QueryEscape(`title:elite*`))

	_, page := f.search(t, "owner", "search=elite&limit=1&count=true", 200)
	if page.Total == nil || *page.Total != 2 || page.Next == "" {
		t.Fatalf("unexpected first page: %+v", page)
	}
	_, second := f.search(t, "owner", "search=elite&limit=1&cursor="+page.Next, 200)
	if len(second.Items) != 1 || second.Items[0].ID == page.Items[0].ID || second.Next != "" {
		t.Fatalf("unexpected second page: %+v", second)
	}
	f.search(t, "owner", "search=cucina&cursor="+page.Next, 400)
	f.search(t, "owner", "search=elite&sort=title", 400)
	f.search(t, "owner", "search=ab&match=substring", 400)
	f.search(t, "owner", "search=%2B%2B", 400)
	f.search(t, "owner", "match=words", 400)

	f.req(t, f.data, "owner", "PATCH", first, `{"title":"Orto"}`, "*", 200)
	check("search=cucina")
	check("search=orto", "Orto")
	f.req(t, f.data, "owner", "DELETE", first, "", "*", 204)
	check("search=orto")
	trash := f.req(t, f.data, "owner", "GET", "/api/v1/entities/books/trash", "", "", 200)
	var deleted searchPage
	if err := json.Unmarshal(trash.Body.Bytes(), &deleted); err != nil {
		t.Fatal(err)
	}
	f.req(t, f.data, "owner", "POST", "/api/v1/entities/books/trash/"+deleted.Items[0].ID+"/restore", "", "", 200)
	check("search=orto", "Orto")

	f.req(t, f.admin, "admin", "PUT", adminBase+"/books", plain, "", 200)
	f.search(t, "owner", "search=orto", 400)
}
