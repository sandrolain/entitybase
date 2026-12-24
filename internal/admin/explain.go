package admin

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/query"
	"github.com/sandrolain/entitybase/internal/store"
)

var planIndex = regexp.MustCompile(`USING (?:COVERING )?INDEX (\S+)`)

// explain reports how a list query would be executed. Record rules are not
// applied, only the tenant restriction of a tenant scoped entity.
func (s service) explain(w http.ResponseWriter, r *http.Request) error {
	release := s.c.Read()
	defer release()
	e, ok := s.c.Get(r.PathValue("name"))
	if !ok {
		return store.ErrNotFound
	}
	q := store.FindQuery{Schema: e.Schema}
	if e.Schema.TenantScoped {
		// The plan does not depend on the value.
		q.Access = &store.Access{Tenant: "explain"}
	}
	var err error
	if raw := r.URL.Query().Get("filter"); raw != "" {
		if q.Filter, err = query.ParseFilter(json.RawMessage(raw)); err != nil {
			return err
		}
		if err = q.Filter.Validate(e.Entity); err != nil {
			return err
		}
	}
	if q.Sort, err = query.ParseSort(r.URL.Query().Get("sort")); err != nil {
		return err
	}
	if err = query.ValidateSort(q.Sort, e.Entity); err != nil {
		return err
	}
	var steps []string
	if err = s.c.Store.ReadSnapshot(r.Context(), func(view store.ReadSnapshot) error {
		steps, err = view.Explain(r.Context(), q)
		return err
	}); err != nil {
		return err
	}
	indexes := []string{}
	fullScan := false
	table := "SCAN ent_" + e.Version.Name
	for _, step := range steps {
		if match := planIndex.FindStringSubmatch(step); match != nil && !slices.Contains(indexes, match[1]) {
			indexes = append(indexes, match[1])
		}
		// A scan through an index used only for ordering still reads every row.
		if step == table || strings.HasPrefix(step, table+" ") {
			fullScan = true
		}
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"full_scan": fullScan, "indexes": indexes, "steps": steps})
	return nil
}
