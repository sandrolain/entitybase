package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/sandrolain/entitybase/internal/audit"
	"github.com/sandrolain/entitybase/internal/auth"
	"github.com/sandrolain/entitybase/internal/catalog"
	"github.com/sandrolain/entitybase/internal/httpx"
	"github.com/sandrolain/entitybase/internal/policy"
	"github.com/sandrolain/entitybase/internal/store"
)

func entityMetadataSchema() map[string]any {
	array := func(items any) map[string]any { return map[string]any{"type": "array", "items": items} }
	object := func(properties map[string]any) map[string]any {
		return map[string]any{"type": "object", "properties": properties}
	}
	str := map[string]any{"type": "string"}
	boolean := map[string]any{"type": "boolean"}
	integer := map[string]any{"type": "integer"}
	return object(map[string]any{
		"name": str, "version": integer, "label": str, "schema": map[string]any{"type": "object"},
		"relations": array(object(map[string]any{"field": str, "entity": str, "kind": str, "accessible": boolean})),
		"files":     array(object(map[string]any{"field": str, "max_size": integer, "max_count": integer, "content_types": array(str)})),
		"secrets":   array(object(map[string]any{"field": str, "mode": str, "max_size": integer})),
		"search":    array(str), "indexes": array(object(map[string]any{"fields": array(str), "array": boolean, "fold": boolean})),
		"unindexed": boolean, "trash": boolean, "assigned": array(str), "operations": array(str), "display": object(map[string]any{"label": str, "title": str, "columns": array(str), "order": array(str)}),
	})
}

// patchErrors describes the error responses of the routes that patch a record.
var patchErrors = map[string]string{
	"400": "The body is not valid JSON",
	"409": "A test operation failed, or the record conflicts with another one",
	"412": "The record has a different revision than If-Match",
	"415": "The media type is not supported",
	"422": "The patch or the resulting record is not valid",
}

func register(m *http.ServeMux, st store.Store, c *catalog.Catalog, verifier *auth.Verifier, sink audit.Sink, reload func(context.Context) error, secretsReady bool) {
	cfg := huma.DefaultConfig("Entitybase", "1.0")
	cfg.OpenAPIPath = ""
	cfg.DocsPath = ""
	cfg.SchemasPath = ""
	h := humago.New(m, cfg)
	s := service{c: c, globalAdminRole: verifier.GlobalAdminRole(), sink: sink, secretsReady: secretsReady}
	base := "/_admin/v1/entities"
	routes := []struct {
		method, path, id string
		fn               func(http.ResponseWriter, *http.Request) error
	}{
		{"GET", "/_admin/v1/me", "getCaller", s.me},
		{"GET", base, "listEntities", s.list},
		{"POST", base, "createEntity", s.publish},
		{"GET", base + "/{name}", "getEntity", s.detail},
		{"PUT", base + "/{name}", "publishEntity", s.publish},
		{"DELETE", base + "/{name}", "disableEntity", s.disable},
		{"POST", base + "/{name}/enable", "enableEntity", s.enable},
		{"POST", base + "/{name}/validate", "validateEntity", s.validate},
		{"GET", base + "/{name}/invalid", "listInvalid", s.invalid},
		{"GET", base + "/{name}/explain", "explainQuery", s.explain},
		{"GET", base + "/{name}/permissions", "describePermissions", s.permissions},
		{"POST", base + "/{name}/permissions/test", "testPermissions", s.testPermissions},
		{"PATCH", base + "/{name}/records/{id}", "correctRecord", s.patch},
		{"POST", "/_admin/v1/apply", "applyEntities", s.publish},
	}
	for _, route := range routes {
		code := "200"
		if route.id == "createEntity" {
			code = "201"
		}
		if route.method == "DELETE" {
			code = "204"
		}
		op := &huma.Operation{Method: route.method, Path: route.path, OperationID: route.id, Security: []map[string][]string{{"BearerAuth": {}}}, Responses: map[string]*huma.Response{code: {Description: "Success"}, "default": {Description: "Problem details"}, "401": {Description: "Unauthorized"}, "403": {Description: "Forbidden"}, "429": {Description: "Too many requests"}}}
		if route.id == "testPermissions" {
			op.Description = "Evaluate each operation for the supplied roles. Operations that require a readable record include the read rule; depends_on lists the unresolved conditions that can still change the result."
		}
		if route.method == "POST" || route.method == "PUT" || route.method == "PATCH" {
			schema := &huma.Schema{Type: "object"}
			if route.id == "applyEntities" {
				schema = &huma.Schema{Type: "array", Items: schema}
			}
			op.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{"application/json": {Schema: schema}}}
			if route.method == "PATCH" {
				op.RequestBody.Content["application/merge-patch+json"] = &huma.MediaType{Schema: schema}
				limit := 100
				item := &huma.Schema{Type: "object", Required: []string{"op", "path"}, Properties: map[string]*huma.Schema{
					"op":   {Type: "string", Enum: []any{"add", "remove", "replace", "test"}},
					"path": {Type: "string"}, "value": {},
				}}
				op.RequestBody.Content["application/json-patch+json"] = &huma.MediaType{Schema: &huma.Schema{Type: "array", MaxItems: &limit, Items: item}}
				if route.id == "correctRecord" {
					for status, description := range patchErrors {
						op.Responses[status] = &huma.Response{Description: description}
					}
				}
			}
		}
		if route.id == "testPermissions" {
			maxItems, maxLength, minLength := 50, 200, 1
			op.RequestBody = &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Type: "object", Required: []string{"roles"}, Properties: map[string]*huma.Schema{"roles": {Type: "array", MaxItems: &maxItems, Items: &huma.Schema{Type: "string", MinLength: &minLength, MaxLength: &maxLength}}}}}}}
		}
		if route.id == "applyEntities" || route.id == "publishEntity" {
			op.Parameters = append(op.Parameters, &huma.Param{Name: "force", In: "query", Schema: &huma.Schema{Type: "boolean"}})
		}
		if route.id == "publishEntity" || route.id == "validateEntity" {
			op.Parameters = append(op.Parameters, &huma.Param{Name: "If-Match", In: "header", Schema: &huma.Schema{Type: "string"}})
			op.Responses["412"] = &huma.Response{Description: "If-Match precondition failed"}
		}
		if route.id == "publishEntity" {
			op.Responses[code].Headers = map[string]*huma.Param{"ETag": {Schema: &huma.Schema{Type: "string"}}}
		}
		if route.id == "getCaller" {
			op.Responses[code].Content = map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Type: "object", Required: []string{"subject", "can_publish"}, Properties: map[string]*huma.Schema{"subject": {Type: "string"}, "can_publish": {Type: "boolean"}}}}}
		}
		if route.id == "validateEntity" {
			modeItem := &huma.Schema{Type: "object", Required: []string{"field", "stored_mode", "count"}, Properties: map[string]*huma.Schema{
				"field": {Type: "string"}, "stored_mode": {Type: "string", Enum: []any{"server", "client"}}, "count": {Type: "integer"},
			}}
			recoveryItem := &huma.Schema{Type: "object", Required: []string{"field", "count"}, Properties: map[string]*huma.Schema{"field": {Type: "string"}, "count": {Type: "integer"}}}
			op.Responses[code].Content = map[string]*huma.MediaType{"application/json": {Schema: &huma.Schema{Type: "object", Properties: map[string]*huma.Schema{
				"secret_modes":    {Type: "array", Items: modeItem},
				"secret_recovery": {Type: "array", Items: recoveryItem},
			}}}}
		}
		if route.id == "getEntity" || route.id == "createEntity" {
			op.Responses[code].Headers = map[string]*huma.Param{"ETag": {Schema: &huma.Schema{Type: "string"}}}
		}
		if route.id == "listInvalid" {
			op.Parameters = append(op.Parameters, &huma.Param{Name: "limit", In: "query", Schema: &huma.Schema{Type: "integer"}}, &huma.Param{Name: "cursor", In: "query", Schema: &huma.Schema{Type: "string"}})
		}
		if route.id == "explainQuery" {
			op.Parameters = append(op.Parameters, &huma.Param{Name: "filter", In: "query", Schema: &huma.Schema{Type: "string"}}, &huma.Param{Name: "sort", In: "query", Schema: &huma.Schema{Type: "string"}})
		}
		for _, param := range []string{"name", "id"} {
			if strings.Contains(route.path, "{"+param+"}") {
				op.Parameters = append(op.Parameters, &huma.Param{Name: param, In: "path", Required: true, Schema: &huma.Schema{Type: "string"}})
			}
		}
		h.OpenAPI().AddOperation(op)
		h.Adapter().Handle(op, func(ctx huma.Context) {
			r, w := humago.Unwrap(ctx)
			if err := route.fn(w, r); err != nil {
				if sink != nil && route.id == "correctRecord" && !auth.Disabled(r.Context()) && errors.Is(err, store.ErrNotFound) {
					sink.Record(audit.Entry("access_denied", actor(r), r.Method, r.URL.Path, http.StatusNotFound))
				}
				httpx.Error(w, r, err)
			}
		})
	}
	m.HandleFunc("POST /_admin/v1/jwks/reload", func(w http.ResponseWriter, r *http.Request) {
		var err error
		if reload != nil {
			err = reload(r.Context())
		} else {
			err = verifier.Reload(r.Context())
		}
		if sink != nil {
			action := "jwks_reload_success"
			status := 204
			if err != nil {
				action, status = "jwks_reload_failure", 503
			}
			sink.Record(audit.Entry(action, actor(r), r.Method, r.URL.Path, status))
		}
		if err != nil {
			httpx.WriteProblem(w, 503, "JWKS reload failed")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	deliveries := deliveryService{store: st, sink: sink}
	m.HandleFunc("GET /_admin/v1/deliveries", deliveries.list)
	m.HandleFunc("POST /_admin/v1/deliveries/{id}/retry", deliveries.retry)
	m.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		raw, err := json.Marshal(h.OpenAPI())
		if err != nil {
			httpx.Error(w, r, err)
			return
		}
		var doc map[string]any
		if err = json.Unmarshal(raw, &doc); err != nil {
			httpx.Error(w, r, err)
			return
		}
		paths := doc["paths"].(map[string]any)
		entityItem := map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "label": map[string]any{"type": "string"}, "operations": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}
		entityList := map[string]any{"type": "object", "properties": map[string]any{"items": map[string]any{"type": "array", "items": entityItem}}}
		paths["/api/v1/entities"] = map[string]any{"get": map[string]any{"operationId": "listAccessibleEntities", "responses": map[string]any{"200": map[string]any{"description": "Entities with at least one available operation", "content": map[string]any{"application/json": map[string]any{"schema": entityList}}}}}}
		paths["/api/v1/batch"] = map[string]any{"post": describeBatch()}
		paths["/_admin/v1/jwks/reload"] = map[string]any{"post": map[string]any{"operationId": "reloadJWKS", "security": []any{map[string]any{"BearerAuth": []any{}}}, "responses": map[string]any{"204": map[string]any{"description": "Success"}, "401": map[string]any{"description": "Unauthorized"}, "403": map[string]any{"description": "Forbidden"}, "429": map[string]any{"description": "Too many requests"}, "503": map[string]any{"description": "JWKS reload failed"}}}}
		paths["/_admin/v1/deliveries"] = map[string]any{"get": map[string]any{"operationId": "listDeliveries", "security": []any{map[string]any{"BearerAuth": []any{}}}, "parameters": []any{map[string]any{"name": "status", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"failed", "pending"}}}, map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "maximum": 200}}}, "responses": map[string]any{"200": map[string]any{"description": "Webhook deliveries"}, "400": map[string]any{"description": "Invalid query"}}}}
		paths["/_admin/v1/deliveries/{id}/retry"] = map[string]any{"post": map[string]any{"operationId": "retryDelivery", "security": []any{map[string]any{"BearerAuth": []any{}}}, "parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}}, "responses": map[string]any{"204": map[string]any{"description": "Success"}, "404": map[string]any{"description": "Delivery not found"}}}}
		components, ok := doc["components"].(map[string]any)
		if !ok {
			components = map[string]any{}
			doc["components"] = components
		}
		components["securitySchemes"] = map[string]any{"BearerAuth": map[string]any{"type": "http", "scheme": "bearer", "bearerFormat": "JWT"}}
		schemas, ok := components["schemas"].(map[string]any)
		if !ok {
			schemas = map[string]any{}
			components["schemas"] = schemas
		}
		for _, e := range c.Entries() {
			if e.Version.Status != "active" {
				continue
			}
			name := e.Version.Name
			component := "Entity_" + name
			var schema any
			if err = httpx.Decode(strings.NewReader(string(e.Entity.Schema)), &schema); err != nil {
				httpx.Error(w, r, err)
				return
			}
			// JSON pointer references need to resolve against the embedded schema.
			root := schema.(map[string]any)
			if _, hasID := root["$id"]; !hasID {
				if hasAnchor(schema) {
					root["$id"] = "https://entitybase.invalid/schemas/" + name
				} else {
					rewriteRefs(schema, "#/components/schemas/"+component)
				}
			}
			schemas[component] = schema
			b := "/api/v1/entities/" + name
			ref := map[string]any{"$ref": "#/components/schemas/" + component}
			type dataRoute struct {
				path, method, code string
				body               bool
			}
			routes := []dataRoute{
				{b, "get", "200", false}, {b, "post", "201", true}, {b + "/query", "post", "200", false},
				{b + "/{id}", "get", "200", false}, {b + "/{id}", "put", "201", true}, {b + "/{id}", "patch", "200", true}, {b + "/{id}", "delete", "204", false}, {b + "/schema", "get", "200", false}, {b + "/metadata", "get", "200", false}, {b + "/{id}/permissions", "get", "200", false}, {b + "/changes", "get", "200", false},
			}
			if e.Entity.Trash != nil {
				routes = append(routes,
					dataRoute{b + "/trash", "get", "200", false},
					dataRoute{b + "/trash/{id}/restore", "post", "200", false},
					dataRoute{b + "/trash/{id}", "delete", "204", false},
				)
			}
			for _, route := range routes {
				item, ok := paths[route.path].(map[string]any)
				if !ok {
					item = map[string]any{}
					paths[route.path] = item
				}
				response := map[string]any{"description": "Success"}
				op := map[string]any{"responses": map[string]any{route.code: response, "401": map[string]any{"description": "Unauthorized"}, "403": map[string]any{"description": "Forbidden"}, "404": map[string]any{"description": "Not Found"}, "429": map[string]any{"description": "Too many requests"}}, "security": []any{map[string]any{"BearerAuth": []any{}}}}
				ruleOp := "read"
				switch route.method {
				case "post":
					if route.body {
						ruleOp = "create"
					}
				case "put":
					ruleOp = "create"
				case "patch":
					ruleOp = "update"
				case "delete":
					ruleOp = "delete"
				}
				isTrash := strings.HasPrefix(route.path, b+"/trash")
				if isTrash {
					ruleOp = policy.RestoreOperation(e.Entity)
				}
				if _, public, _ := e.Entity.Rule(ruleOp); public {
					op["security"] = []any{map[string]any{}, map[string]any{"BearerAuth": []any{}}}
				}
				record := map[string]any{"type": "object", "properties": map[string]any{
					"id":             map[string]any{"type": "string", "format": "uuid"},
					"revision":       map[string]any{"type": "integer"},
					"schema_version": map[string]any{"type": "integer"},
					"created_at":     map[string]any{"type": "string", "format": "date-time"},
					"updated_at":     map[string]any{"type": "string", "format": "date-time"},
					"data":           ref,
					"expand": map[string]any{"type": "object", "description": "Expanded direct relations or inverse paths (entity.relation). Direct paths take precedence when ambiguous.", "additionalProperties": map[string]any{"oneOf": []any{
						map[string]any{"type": "object", "additionalProperties": true},
						map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}},
						map[string]any{"type": "object", "required": []string{"items", "truncated"}, "properties": map[string]any{"items": map[string]any{"type": "array", "items": map[string]any{"type": "object", "additionalProperties": true}}, "truncated": map[string]any{"type": "boolean"}}},
					}}},
					"warnings": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "message": map[string]any{"type": "string"}}}},
				}}
				isList := route.path == b+"/query" || (route.method == "get" && route.path == b)
				if route.code != "204" {
					var responseSchema any = record
					if isList {
						responseSchema = map[string]any{"type": "object", "properties": map[string]any{"items": map[string]any{"type": "array", "items": record}, "next_cursor": map[string]any{"type": "string"}, "total": map[string]any{"type": "integer"}}}
					}
					if route.path == b+"/changes" {
						responseSchema = describeChanges(op, record)
					}
					if route.path == b+"/schema" {
						responseSchema = map[string]any{"type": "object"}
					}
					if route.path == b+"/metadata" {
						responseSchema = entityMetadataSchema()
					}
					if strings.HasSuffix(route.path, "/permissions") {
						responseSchema = map[string]any{"type": "object", "required": []string{"operations"}, "properties": map[string]any{"operations": map[string]any{"type": "object", "required": []string{"read", "update", "delete", "reveal"}, "properties": map[string]any{"read": map[string]any{"type": "boolean"}, "update": map[string]any{"type": "boolean"}, "delete": map[string]any{"type": "boolean"}, "reveal": map[string]any{"type": "boolean"}}}}}
					}
					response["content"] = map[string]any{"application/json": map[string]any{"schema": responseSchema}}
				}
				if isList {
					props := map[string]any{"filter": map[string]any{"type": "object"}, "sort": map[string]any{"type": "string"}, "fields": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}, "cursor": map[string]any{"type": "string"}, "count": map[string]any{"type": "boolean"}, "search": map[string]any{"type": "string", "description": "Text search over the search fields, ordered by relevance; excludes sort."}, "match": map[string]any{"type": "string", "enum": []string{"words", "substring"}}, "expand": map[string]any{"type": "array", "description": "Direct paths (relation.nested_relation) or one-level inverse paths (entity.relation). Direct paths take precedence when ambiguous.", "items": map[string]any{"type": "string"}}}
					if route.method == "post" {
						op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "properties": props}}}}
					} else {
						params := []any{}
						for _, key := range []string{"filter", "sort", "fields", "limit", "cursor", "count", "expand", "search", "match"} {
							schema := props[key]
							if key == "filter" {
								schema = map[string]any{"type": "string"}
							}
							params = append(params, map[string]any{"name": key, "in": "query", "schema": schema})
						}
						op["parameters"] = params
					}
				}
				if strings.Contains(route.path, "{id}") {
					op["parameters"] = []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}}
					if route.method == "get" && route.path == b+"/{id}" {
						op["parameters"] = append(op["parameters"].([]any),
							map[string]any{"name": "fields", "in": "query", "description": "Comma separated top-level fields to return in data. Unknown names are ignored; an empty value returns every field.", "schema": map[string]any{"type": "string"}},
							map[string]any{"name": "expand", "in": "query", "description": "Comma separated paths: direct (relation.nested_relation) or one-level inverse (entity.relation). Direct paths take precedence when ambiguous. A relation can be expanded even when it is not in fields.", "schema": map[string]any{"type": "string"}},
						)
					}
				}
				if route.body {
					content := map[string]any{"application/json": map[string]any{"schema": ref}}
					if route.method == "patch" {
						patch := map[string]any{"schema": map[string]any{"type": "object"}}
						content["application/json"] = patch
						content["application/merge-patch+json"] = patch
						content["application/json-patch+json"] = map[string]any{"schema": map[string]any{"type": "array", "maxItems": 100, "items": map[string]any{"type": "object", "required": []string{"op", "path"}, "properties": map[string]any{"op": map[string]any{"type": "string", "enum": []string{"add", "remove", "replace", "test"}}, "path": map[string]any{"type": "string"}, "value": map[string]any{}}}}}
						responses := op["responses"].(map[string]any)
						for status, description := range patchErrors {
							responses[status] = map[string]any{"description": description}
						}
					}
					op["requestBody"] = map[string]any{"required": true, "content": content}
				}
				if strings.HasSuffix(route.path, "/permissions") {
					op["description"] = "Update is evaluated against the current record. A change may still be refused after the proposed record is checked."
				}
				if route.method == "put" {
					op["description"] = "Create with a client-selected UUIDv7. An identical request by the same subject and tenant returns the current record if it still exists. Data is included only when currently readable."
					op["parameters"] = []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string", "format": "uuid", "pattern": "^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"}}}
					response["headers"] = map[string]any{"Location": map[string]any{"schema": map[string]any{"type": "string"}}, "ETag": map[string]any{"schema": map[string]any{"type": "string"}}}
					responses := op["responses"].(map[string]any)
					response["description"] = "Created"
					responses["200"] = map[string]any{"description": "Identical retry", "content": response["content"], "headers": response["headers"]}
					responses["400"] = map[string]any{"description": "Invalid UUIDv7 or JSON"}
					responses["409"] = map[string]any{"description": "Conflict"}
					responses["410"] = map[string]any{"description": "Previously created record deleted"}
					responses["412"] = map[string]any{"description": "If-Match precondition failed"}
					responses["415"] = map[string]any{"description": "Unsupported media type"}
					responses["422"] = map[string]any{"description": "Validation failed"}
				}
				if isTrash {
					describeTrash(op, response, route.method)
				}
				item[route.method] = op
			}
			if len(e.Entity.Files) > 0 {
				fileMeta := map[string]any{"type": "object", "required": []string{"id", "field", "name", "content_type", "size", "sha256", "created_at"}, "properties": map[string]any{
					"id": map[string]any{"type": "string"}, "field": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "content_type": map[string]any{"type": "string"}, "size": map[string]any{"type": "integer", "format": "int64"}, "sha256": map[string]any{"type": "string"}, "created_at": map[string]any{"type": "string", "format": "date-time"},
				}}
				fileRoutes := []struct{ path, method, operation string }{
					{b + "/{id}/files", "get", "read"},
					{b + "/{id}/files/{field}", "post", "update"},
					{b + "/{id}/files/{field}/{fileId}", "get", "read"},
					{b + "/{id}/files/{field}/{fileId}", "delete", "update"},
				}
				for _, route := range fileRoutes {
					item, ok := paths[route.path].(map[string]any)
					if !ok {
						item = map[string]any{}
						paths[route.path] = item
					}
					responses := map[string]any{"401": map[string]any{"description": "Unauthorized"}, "403": map[string]any{"description": "Forbidden"}, "429": map[string]any{"description": "Too many requests"}}
					op := map[string]any{"responses": responses, "security": []any{map[string]any{"BearerAuth": []any{}}}, "parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}}}
					if _, public, _ := e.Entity.Rule(route.operation); public {
						op["security"] = []any{map[string]any{}, map[string]any{"BearerAuth": []any{}}}
					}
					switch route.method {
					case "get":
						if strings.HasSuffix(route.path, "/files") {
							responses["200"] = map[string]any{"description": "File metadata", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "required": []string{"items"}, "properties": map[string]any{"items": map[string]any{"type": "array", "items": fileMeta}}}}}}
						} else {
							responses["200"] = map[string]any{"description": "File content", "content": map[string]any{"application/octet-stream": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}
							op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "field", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}, map[string]any{"name": "fileId", "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
						}
						responses["404"] = map[string]any{"description": "Record, field, or file unavailable"}
					case "post":
						responses["201"] = map[string]any{"description": "File uploaded", "content": map[string]any{"application/json": map[string]any{"schema": fileMeta}}}
						responses["404"] = map[string]any{"description": "Record, field, or entity unavailable"}
						responses["409"] = map[string]any{"description": "File limit reached or record changed"}
						responses["412"] = map[string]any{"description": "If-Match precondition failed"}
						responses["413"] = map[string]any{"description": "File exceeds the configured size limit"}
						responses["507"] = map[string]any{"description": "Insufficient storage space for file upload"}
						responses["415"] = map[string]any{"description": "Unsupported multipart or file media type"}
						responses["422"] = map[string]any{"description": "Record validation failed"}
						op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "field", "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
						op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"multipart/form-data": map[string]any{"schema": map[string]any{"type": "object", "required": []string{"file"}, "properties": map[string]any{"file": map[string]any{"type": "string", "format": "binary"}}}}}}
					case "delete":
						responses["204"] = map[string]any{"description": "File removed"}
						responses["404"] = map[string]any{"description": "Record, field, or file unavailable"}
						responses["409"] = map[string]any{"description": "Record changed"}
						responses["412"] = map[string]any{"description": "If-Match precondition failed"}
						op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "field", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}, map[string]any{"name": "fileId", "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
					}
					item[route.method] = op
				}
			}
			if len(e.Entity.Secrets) > 0 {
				paths[b+"/secrets/reveal"] = bulkSecretRevealOperation()
				secretRoutes := []struct{ path, method string }{
					{b + "/{id}/secrets", "get"},
					{b + "/{id}/secrets/{field}", "put"},
					{b + "/{id}/secrets/{field}", "delete"},
					{b + "/{id}/secrets/{field}/reveal", "post"},
				}
				for _, route := range secretRoutes {
					item, ok := paths[route.path].(map[string]any)
					if !ok {
						item = map[string]any{}
						paths[route.path] = item
					}
					responses := map[string]any{"401": map[string]any{"description": "Unauthorized"}, "403": map[string]any{"description": "Forbidden"}}
					op := map[string]any{"responses": responses, "security": []any{map[string]any{"BearerAuth": []any{}}}, "parameters": []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}}}
					if route.method == "get" {
						meta := map[string]any{"type": "object", "required": []string{"field", "set", "mode"}, "properties": map[string]any{"field": map[string]any{"type": "string"}, "set": map[string]any{"type": "boolean"}, "updated_at": map[string]any{"type": "string", "format": "date-time"}, "mode": map[string]any{"type": "string", "enum": []string{"server", "client"}}, "stored_mode": map[string]any{"type": "string", "enum": []string{"server", "client"}}, "recovery": map[string]any{"type": "string"}, "recipients": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}}}
						responses["200"] = map[string]any{"description": "Secret metadata", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object", "required": []string{"items", "tenant"}, "properties": map[string]any{"items": map[string]any{"type": "array", "items": meta}, "tenant": map[string]any{"type": "string", "description": "Tenant of the record, part of the protection of values sealed by the client"}}}}}}
						responses["404"] = map[string]any{"description": "Record or entity unavailable"}
					} else {
						op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "field", "in": "path", "required": true, "schema": map[string]any{"type": "string"}})
						switch route.method {
						case "put":
							responses["204"] = map[string]any{"description": "Secret saved", "headers": map[string]any{"ETag": map[string]any{"schema": map[string]any{"type": "string"}}}}
							responses["409"] = map[string]any{"description": "Record changed"}
							responses["404"] = map[string]any{"description": "Record, entity, or secret field unavailable"}
							responses["412"] = map[string]any{"description": "If-Match precondition failed"}
							responses["413"] = map[string]any{"description": "Secret exceeds the configured size limit"}
							responses["415"] = map[string]any{"description": "Unsupported media type"}
							responses["422"] = map[string]any{"description": "Secret value is invalid"}
							responses["503"] = map[string]any{"description": "Secret service unavailable"}
							op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "If-Match", "in": "header", "schema": map[string]any{"type": "string"}})
							body := map[string]any{"oneOf": []any{map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "string"}}}, map[string]any{"type": "object", "required": []string{"sealed"}, "properties": map[string]any{"sealed": clientSealedSchema()}}}}
							op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": body}}}
						case "delete":
							responses["204"] = map[string]any{"description": "Secret removed", "headers": map[string]any{"ETag": map[string]any{"schema": map[string]any{"type": "string"}}}}
							responses["404"] = map[string]any{"description": "Record, entity, or secret field unavailable"}
							responses["409"] = map[string]any{"description": "Record changed"}
							responses["412"] = map[string]any{"description": "If-Match precondition failed"}
							op["parameters"] = append(op["parameters"].([]any), map[string]any{"name": "If-Match", "in": "header", "schema": map[string]any{"type": "string"}})
						case "post":
							value := map[string]any{"oneOf": []any{map[string]any{"type": "object", "required": []string{"value"}, "properties": map[string]any{"value": map[string]any{"type": "string"}}}, map[string]any{"type": "object", "required": []string{"sealed", "tenant"}, "properties": map[string]any{"sealed": clientSealedSchema(), "tenant": map[string]any{"type": "string"}}}}}
							responses["200"] = map[string]any{"description": "Revealed secret", "content": map[string]any{"application/json": map[string]any{"schema": value}}}
							responses["404"] = map[string]any{"description": "Record or secret unavailable"}
							responses["409"] = map[string]any{"description": "Entity disabled"}
							responses["503"] = map[string]any{"description": "Secret service unavailable"}
							responses["415"] = map[string]any{"description": "Unsupported media type"}
						}
					}
					item[route.method] = op
				}
			}
		}
		httpx.JSON(w, 200, doc)
	})
}

func bulkSecretRevealOperation() map[string]any {
	item := map[string]any{"type": "object", "required": []string{"id", "field"}, "properties": map[string]any{"id": map[string]any{"type": "string"}, "field": map[string]any{"type": "string"}}}
	request := map[string]any{"type": "object", "required": []string{"items"}, "properties": map[string]any{"items": map[string]any{"type": "array", "minItems": 1, "maxItems": 50, "uniqueItems": true, "items": item}}}
	answerItem := map[string]any{"type": "object", "required": []string{"id", "field"}, "properties": map[string]any{"id": map[string]any{"type": "string"}, "field": map[string]any{"type": "string"}, "value": map[string]any{"type": "string"}, "sealed": map[string]any{"type": "object"}, "tenant": map[string]any{"type": "string"}}}
	answer := map[string]any{"type": "object", "required": []string{"items"}, "properties": map[string]any{"items": map[string]any{"type": "array", "items": answerItem}}}
	responses := map[string]any{}
	for code, description := range map[string]string{"401": "Unauthorized", "403": "Forbidden", "404": "Record or secret unavailable", "409": "Entity disabled", "415": "Unsupported media type", "422": "Invalid request", "503": "Secret service unavailable"} {
		responses[code] = map[string]any{"description": description}
	}
	responses["200"] = map[string]any{"description": "Revealed secrets", "content": map[string]any{"application/json": map[string]any{"schema": answer}}}
	return map[string]any{"post": map[string]any{"security": []any{map[string]any{"BearerAuth": []any{}}}, "responses": responses, "requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": request}}}}}
}

func clientSealedSchema() map[string]any {
	return map[string]any{"type": "object", "required": []string{"version", "suite", "label", "ciphertext", "key_commitment", "signer", "signature", "recipients"}, "properties": map[string]any{"version": map[string]any{"type": "integer"}, "suite": map[string]any{"type": "string"}, "label": map[string]any{"type": "string"}, "ciphertext": map[string]any{"type": "string", "format": "byte"}, "key_commitment": map[string]any{"type": "string", "format": "byte"}, "signer": map[string]any{"type": "string"}, "signature": map[string]any{"type": "string", "format": "byte"}, "recipients": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"id", "key"}, "properties": map[string]any{"id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string", "format": "byte"}}}}}}
}

func describeTrash(op, response map[string]any, method string) {
	responses := op["responses"].(map[string]any)
	delete(responses, "403")
	responses["404"] = map[string]any{"description": "Trash entry or entity unavailable"}
	responses["409"] = map[string]any{"description": "Entity disabled or restore conflict"}
	groupID := map[string]any{"type": "string", "format": "uuid"}
	if method != "get" {
		op["parameters"] = []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": groupID, "description": "Group UUID returned by the listing."}}
		if method == "post" {
			op["description"] = "Restore the deleted group. Returns the root record when readable."
			response["headers"] = map[string]any{"ETag": map[string]any{"schema": map[string]any{"type": "string"}}}
			responses["204"] = map[string]any{"description": "Restored successfully. The root record is unavailable to the caller."}
		} else {
			op["description"] = "Permanently remove the deleted group from the trash."
		}
		return
	}
	op["description"] = "List deleted roots accessible to the caller. A page may be empty when the scan budget is reached. Continue while next_cursor is non-empty."
	responses["400"] = map[string]any{"description": "Invalid limit or cursor"}
	op["parameters"] = []any{
		map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 20}},
		map[string]any{"name": "cursor", "in": "query", "schema": map[string]any{"type": "string"}, "description": "Opaque next_cursor returned by the previous page."},
	}
	stamp := map[string]any{"type": "string", "format": "date-time"}
	item := map[string]any{"type": "object", "required": []string{"id", "record_id", "deleted_at", "expires_at"}, "properties": map[string]any{
		"id": groupID, "record_id": map[string]any{"type": "string", "format": "uuid"}, "deleted_at": stamp, "expires_at": stamp,
		"title": map[string]any{"type": "string", "description": "Display title when the caller may read the deleted record."},
	}}
	response["content"] = map[string]any{"application/json": map[string]any{"schema": map[string]any{
		"type": "object", "required": []string{"items", "next_cursor"}, "properties": map[string]any{
			"items": map[string]any{"type": "array", "items": item}, "next_cursor": map[string]any{"type": "string"},
		},
	}}}
}

func describeBatch() map[string]any {
	text := map[string]any{"type": "string"}
	uuid := map[string]any{"type": "string", "format": "uuid"}
	object := map[string]any{"type": "object", "additionalProperties": true}
	revision := map[string]any{"type": "integer", "minimum": 1}
	operation := func(op string, required []string, props map[string]any) map[string]any {
		props["op"], props["entity"] = map[string]any{"type": "string", "const": op}, text
		return map[string]any{"type": "object", "required": append([]string{"op", "entity"}, required...), "properties": props, "additionalProperties": false}
	}
	update := operation("update", []string{"id"}, map[string]any{"id": uuid, "if_match": revision, "merge": object, "json_patch": map[string]any{"type": "array", "items": object}})
	update["oneOf"] = []any{map[string]any{"required": []string{"merge"}}, map[string]any{"required": []string{"json_patch"}}}
	request := map[string]any{"type": "object", "required": []string{"operations"}, "additionalProperties": false, "properties": map[string]any{
		"operations": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"oneOf": []any{
			operation("create", []string{"data"}, map[string]any{"id": uuid, "data": object}),
			update,
			operation("delete", []string{"id"}, map[string]any{"id": uuid, "if_match": revision}),
		}}},
	}}
	result := map[string]any{"type": "object", "required": []string{"op", "entity", "id", "status"}, "properties": map[string]any{
		"op": text, "entity": text, "id": uuid, "revision": revision, "status": map[string]any{"type": "integer", "enum": []int{200, 201, 204}},
	}}
	problem := map[string]any{"application/problem+json": map[string]any{"schema": map[string]any{"type": "object", "properties": map[string]any{
		"type": text, "title": text, "status": map[string]any{"type": "integer"}, "entity": text,
		"index": map[string]any{"type": "integer", "description": "Position of the refused operation, from 0."},
	}}}}
	responses := map[string]any{"200": map[string]any{"description": "All operations were saved", "content": map[string]any{"application/json": map[string]any{"schema": map[string]any{
		"type": "object", "required": []string{"results"}, "properties": map[string]any{"results": map[string]any{"type": "array", "items": result}},
	}}}}}
	for code, description := range map[string]string{
		"400": "Invalid request", "401": "Unauthorized", "403": "Forbidden", "404": "Not Found", "409": "Conflict",
		"412": "The record has another revision", "413": "Request too large", "422": "Invalid data", "429": "Too many requests",
	} {
		responses[code] = map[string]any{"description": description, "content": problem}
	}
	return map[string]any{
		"operationId": "writeRecords",
		"description": "Create, update and delete up to 100 records in one transaction. When one operation is refused, nothing is saved.",
		"security":    []any{map[string]any{}, map[string]any{"BearerAuth": []any{}}},
		"requestBody": map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{"schema": request}}},
		"responses":   responses,
	}
}

func describeChanges(op, record map[string]any) map[string]any {
	op["description"] = "Read a page of changes visible to the caller. Omit since for a full sync. Pass the returned cursor as since to continue paging or to request the next incremental sync."
	op["parameters"] = []any{
		map[string]any{"name": "since", "in": "query", "schema": map[string]any{"type": "string"}, "description": "Opaque cursor returned by a previous changes request."},
		map[string]any{"name": "limit", "in": "query", "schema": map[string]any{"type": "integer", "minimum": 1, "maximum": 200, "default": 20}},
	}
	responses := op["responses"].(map[string]any)
	responses["400"] = map[string]any{"description": "Invalid limit or cursor"}
	responses["404"] = map[string]any{"description": "Entity not found"}
	responses["409"] = map[string]any{"description": "Entity disabled"}
	responses["410"] = map[string]any{"description": "Cursor expired or visibility changed. Discard the local copy and restart without since."}

	delete(record["properties"].(map[string]any), "expand")
	key := map[string]any{"type": "string", "description": "Stable, opaque record key encoded as base64url."}
	change := func(op string, props map[string]any, required []string) map[string]any {
		props["op"] = map[string]any{"type": "string", "const": op}
		props["key"] = key
		return map[string]any{"type": "object", "required": required, "properties": props, "additionalProperties": false}
	}
	return map[string]any{"type": "object", "required": []string{"changes", "cursor", "more"}, "properties": map[string]any{
		"changes": map[string]any{"type": "array", "items": map[string]any{"oneOf": []any{
			change("upsert", map[string]any{"record": record}, []string{"op", "key", "record"}),
			change("remove", map[string]any{}, []string{"op", "key"}),
		}}},
		"cursor": map[string]any{"type": "string"},
		"more":   map[string]any{"type": "boolean"},
	}}
}

func rewriteRefs(v any, prefix string) {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["$id"]; ok {
			return
		}
		for k, v := range x {
			if k == "$ref" || k == "$dynamicRef" || k == "$recursiveRef" {
				if s, ok := v.(string); ok && (s == "#" || strings.HasPrefix(s, "#/")) {
					x[k] = prefix + strings.TrimPrefix(s, "#")
				}
			}
			rewriteRefs(v, prefix)
		}
	case []any:
		for _, v := range x {
			rewriteRefs(v, prefix)
		}
	}
}

func hasAnchor(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			if k == "$anchor" || k == "$dynamicAnchor" || k == "$recursiveAnchor" || hasAnchor(v) {
				return true
			}
		}
	case []any:
		for _, v := range x {
			if hasAnchor(v) {
				return true
			}
		}
	}
	return false
}
