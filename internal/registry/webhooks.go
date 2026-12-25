package registry

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/sandrolain/entitybase/internal/query"
)

var (
	webhookNamePattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	webhookSecretPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
)

// Webhook is a declarative webhook configuration. FilterAST is compiled at
// parse time and intentionally stays out of the serialized definition.
type Webhook struct {
	Name      string           `json:"name"`
	Events    []string         `json:"events,omitempty"`
	Schedule  *WebhookSchedule `json:"schedule,omitempty"`
	URL       string           `json:"url"`
	SecretEnv string           `json:"secretEnv"`
	FilterAST *query.Rule      `json:"-"`
}

type WebhookSchedule struct {
	Field         string `json:"field"`
	Filter        string `json:"filter,omitempty"`
	filterPresent bool
}

func (w *Webhook) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("webhook must be an object")
	}
	for key, raw := range fields {
		if string(raw) == "null" {
			return fmt.Errorf("webhook property %q must not be null", key)
		}
		switch key {
		case "name", "events", "schedule", "url", "secretEnv":
		default:
			return fmt.Errorf("unknown webhook property %q", key)
		}
	}
	type plain Webhook
	var decoded plain
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	*w = Webhook(decoded)
	return nil
}

func (s *WebhookSchedule) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("webhook schedule must be an object")
	}
	for key, raw := range fields {
		if string(raw) == "null" {
			return fmt.Errorf("webhook schedule property %q must not be null", key)
		}
		switch key {
		case "field", "filter":
		default:
			return fmt.Errorf("unknown webhook schedule property %q", key)
		}
	}
	type plain WebhookSchedule
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*s = WebhookSchedule(decoded)
	_, s.filterPresent = fields["filter"]
	return nil
}

func validateWebhooks(webhooks []Webhook, schema []byte, indexes []Index, fields map[string]FieldInfo) error {
	if len(webhooks) > 10 {
		return fmt.Errorf("at most 10 webhooks are allowed")
	}
	seen := make(map[string]bool, len(webhooks))
	for i := range webhooks {
		w := &webhooks[i]
		if !webhookNamePattern.MatchString(w.Name) {
			return fmt.Errorf("webhooks[%d].name is invalid", i)
		}
		if seen[w.Name] {
			return fmt.Errorf("duplicate webhook name %q", w.Name)
		}
		seen[w.Name] = true
		_, hasEvents := webhookRawEvents(w)
		if hasEvents == (w.Schedule != nil) {
			return fmt.Errorf("webhooks[%d] must have exactly one of events or schedule", i)
		}
		if hasEvents {
			if len(w.Events) == 0 {
				return fmt.Errorf("webhooks[%d].events must not be empty", i)
			}
			events := map[string]bool{}
			for _, event := range w.Events {
				if event != "create" && event != "update" && event != "delete" {
					return fmt.Errorf("webhooks[%d] has unsupported event %q", i, event)
				}
				if events[event] {
					return fmt.Errorf("webhooks[%d].events contains duplicate %q", i, event)
				}
				events[event] = true
			}
		} else {
			if w.Name == "create" || w.Name == "update" || w.Name == "delete" {
				return fmt.Errorf("webhooks[%d].name is reserved for scheduled webhooks", i)
			}
			if w.Schedule.Field == "" {
				return fmt.Errorf("webhooks[%d].schedule.field is required", i)
			}
			if _, ok := fields[w.Schedule.Field]; !ok || schemaFieldFormat(schema, w.Schedule.Field) != "date-time" {
				return fmt.Errorf("webhooks[%d].schedule.field must name a date-time schema field", i)
			}
			indexed := false
			for _, index := range indexes {
				if len(index.Fields) == 1 && index.Fields[0] == w.Schedule.Field && !index.Fold {
					indexed = true
					break
				}
			}
			if !indexed {
				return fmt.Errorf("webhooks[%d].schedule.field must have a single-field index", i)
			}
			if w.Schedule.filterPresent {
				rule, err := query.ParseRule(w.Schedule.Filter)
				if err != nil {
					return fmt.Errorf("invalid webhooks[%d].schedule.filter: %w", i, err)
				}
				var invalid string
				compilerFields := make(map[string]bool, len(fields))
				for name, info := range fields {
					if info.Kind == "string" || info.Kind == "number" || info.Kind == "integer" || info.Kind == "boolean" || info.Kind == "array" && (info.ItemsKind == "string" || info.ItemsKind == "number" || info.ItemsKind == "integer" || info.ItemsKind == "boolean") {
						compilerFields[name] = true
					}
				}
				var validateRule func(*query.Rule)
				validateRule = func(node *query.Rule) {
					if node == nil || invalid != "" {
						return
					}
					if len(node.And) != 0 {
						for _, child := range node.And {
							validateRule(child)
						}
						return
					}
					if len(node.Or) != 0 {
						for _, child := range node.Or {
							validateRule(child)
						}
						return
					}
					node.Walk(func(ref query.Operand) {
						if ref.Kind != query.RuleField || !compilerFields[ref.Name] {
							invalid = "filter may reference only declared record fields"
						}
					})
					if node.Op == "contains" {
						info := fields[node.Left.Name]
						if node.Left.Kind != query.RuleField || info.Kind != "array" || info.ItemsKind == "" || info.ItemsKind == "object" || info.ItemsKind == "array" {
							invalid = "contains requires an array of scalar values"
						}
					}
				}
				validateRule(rule)
				if invalid != "" {
					return fmt.Errorf("invalid webhooks[%d].schedule.filter: %s", i, invalid)
				}
				w.FilterAST = rule
			}
		}
		if len(w.URL) > 2048 {
			return fmt.Errorf("webhooks[%d].url exceeds 2048 bytes", i)
		}
		parsed, err := url.Parse(w.URL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || strings.Contains(w.URL, "#") {
			return fmt.Errorf("webhooks[%d].url must be an absolute http or https URL without userinfo or fragment", i)
		}
		if !webhookSecretPattern.MatchString(w.SecretEnv) || strings.HasPrefix(w.SecretEnv, "ENTITYBASE_") && !strings.HasPrefix(w.SecretEnv, "ENTITYBASE_WEBHOOK_") {
			return fmt.Errorf("webhooks[%d].secretEnv is invalid", i)
		}
	}
	return nil
}

func webhookRawEvents(w *Webhook) ([]string, bool) {
	return w.Events, w.Events != nil
}

func schemaFieldFormat(schema []byte, path string) string {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil {
		return ""
	}
	property := schemaProperty(root, path)
	format, _ := property["format"].(string)
	return format
}
