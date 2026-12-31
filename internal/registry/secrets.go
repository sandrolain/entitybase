package registry

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// Modes of a secret field: who encrypts the value.
const (
	SecretServer = "server"
	SecretClient = "client"
)

var recoveryKey = regexp.MustCompile(`^hpke:[0-9a-f]{32}$`)

// SecretField declares who encrypts a secret value and its maximum size.
type SecretField struct {
	Mode string `json:"mode,omitempty"`
	// Recovery is the fingerprint of the key that every client value must include.
	Recovery     string `json:"recovery,omitempty"`
	MaxSize      string `json:"maxSize,omitempty"`
	MaxSizeBytes int64  `json:"-"`
}

func (f *SecretField) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("secret field must be an object")
	}
	*f = SecretField{Mode: SecretServer, MaxSize: "64KB", MaxSizeBytes: 64 << 10}
	for key, raw := range fields {
		if string(raw) == "null" {
			return fmt.Errorf("secrets field property %q must not be null", key)
		}
		switch key {
		case "mode":
			if err := json.Unmarshal(raw, &f.Mode); err != nil || f.Mode != SecretServer && f.Mode != SecretClient {
				return fmt.Errorf("secret mode must be server or client")
			}
			continue
		case "recovery":
			if err := json.Unmarshal(raw, &f.Recovery); err != nil || !recoveryKey.MatchString(f.Recovery) {
				return fmt.Errorf("secret recovery must be the fingerprint of a public key, such as hpke: and 32 hexadecimal digits")
			}
			continue
		case "maxSize":
		default:
			return fmt.Errorf("unknown secret field property %q", key)
		}
		if err := json.Unmarshal(raw, &f.MaxSize); err != nil {
			return fmt.Errorf("maxSize must be a string")
		}
		size, err := parseFileSize(f.MaxSize)
		if err != nil {
			return err
		}
		if size > 64<<10 {
			return fmt.Errorf("secret maxSize must not exceed 64KB")
		}
		f.MaxSizeBytes = size
	}
	if f.Mode == SecretClient && f.Recovery == "" {
		return fmt.Errorf("a client secret field requires recovery")
	}
	if f.Mode == SecretServer && f.Recovery != "" {
		return fmt.Errorf("recovery is only for client secret fields")
	}
	return nil
}

func validateSecrets(secrets map[string]SecretField, props map[string]json.RawMessage, relations map[string]Relation, files map[string]FileField) error {
	if len(secrets) > 10 {
		return fmt.Errorf("at most 10 secret fields are allowed")
	}
	reserved := map[string]bool{"id": true, "tenant_id": true, "invalid_since": true, "revision": true, "schema_version": true, "created_at": true, "updated_at": true}
	for name := range secrets {
		if !validName.MatchString(name) || reserved[name] {
			return fmt.Errorf("invalid or reserved secret field name %q", name)
		}
		if _, ok := props[name]; ok {
			return fmt.Errorf("secret field %q conflicts with a schema property", name)
		}
		if _, ok := relations[name]; ok {
			return fmt.Errorf("secret field %q conflicts with a relation", name)
		}
		if _, ok := files[name]; ok {
			return fmt.Errorf("secret field %q conflicts with a file field", name)
		}
	}
	return nil
}

func rejectSecretTestData(tests []RuleTest, secrets map[string]SecretField) error {
	for i, test := range tests {
		for name := range secrets {
			if _, ok := test.Record[name]; ok {
				return fmt.Errorf("tests[%d].record must not contain secret field %q", i, name)
			}
			if _, ok := test.Changes[name]; ok {
				return fmt.Errorf("tests[%d].changes must not contain secret field %q", i, name)
			}
		}
	}
	return nil
}

// secretViolations reports secret fields sent as record data, without their values.
func (e *Entity) secretViolations(data map[string]any) []Violation {
	var out []Violation
	for name := range e.Secrets {
		if _, present := data[name]; present {
			out = append(out, Violation{Path: pointerPath(name), Message: "secret field is not allowed in data"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
