package registry

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
)

var (
	fileSizePattern = regexp.MustCompile(`^([0-9]+)(B|KB|MB|GB)$`)
	mimePattern     = regexp.MustCompile(`^[a-z0-9!#$&^_.+-]+/[a-z0-9!#$&^_.+-]+$`)
	mimeTypePattern = regexp.MustCompile(`^[a-z0-9!#$&^_.+-]+/\*$`)
)

// FileField declares file attachment constraints. A zero MaxSizeBytes means
// that the global files.max_size limit applies.
type FileField struct {
	Multiple     bool     `json:"multiple,omitempty"`
	MaxSize      string   `json:"maxSize,omitempty"`
	MaxSizeBytes int64    `json:"-"`
	Types        []string `json:"types,omitempty"`
}

func (f *FileField) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return fmt.Errorf("file field must be an object")
	}
	*f = FileField{}
	for key, raw := range fields {
		if string(raw) == "null" {
			return fmt.Errorf("files field property %q must not be null", key)
		}
		switch key {
		case "multiple":
			if err := json.Unmarshal(raw, &f.Multiple); err != nil {
				return fmt.Errorf("multiple must be a boolean")
			}
		case "maxSize":
			if err := json.Unmarshal(raw, &f.MaxSize); err != nil {
				return fmt.Errorf("maxSize must be a string")
			}
			size, err := parseFileSize(f.MaxSize)
			if err != nil {
				return err
			}
			f.MaxSizeBytes = size
		case "types":
			if err := json.Unmarshal(raw, &f.Types); err != nil || f.Types == nil {
				return fmt.Errorf("types must be an array")
			}
			if len(f.Types) > 20 {
				return fmt.Errorf("at most 20 file types are allowed")
			}
			for _, value := range f.Types {
				if !mimePattern.MatchString(value) && !mimeTypePattern.MatchString(value) {
					return fmt.Errorf("invalid file MIME type %q", value)
				}
			}
		default:
			return fmt.Errorf("unknown file field property %q", key)
		}
	}
	return nil
}

func parseFileSize(value string) (int64, error) {
	match := fileSizePattern.FindStringSubmatch(value)
	if match == nil {
		return 0, fmt.Errorf("invalid file maxSize %q: expected a positive integer followed by B, KB, MB, or GB", value)
	}
	n, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("invalid file maxSize %q: expected a positive size without overflow", value)
	}
	multiplier := uint64(1)
	switch match[2] {
	case "KB":
		multiplier = 1 << 10
	case "MB":
		multiplier = 1 << 20
	case "GB":
		multiplier = 1 << 30
	}
	if n > math.MaxInt64/multiplier {
		return 0, fmt.Errorf("invalid file maxSize %q: size overflows bytes", value)
	}
	return int64(n * multiplier), nil
}

func validateFiles(files map[string]FileField, props map[string]json.RawMessage, relations map[string]Relation) error {
	if len(files) > 10 {
		return fmt.Errorf("at most 10 file fields are allowed")
	}
	reserved := map[string]bool{"id": true, "tenant_id": true, "invalid_since": true, "revision": true, "schema_version": true, "created_at": true, "updated_at": true}
	for name := range files {
		if !validName.MatchString(name) || reserved[name] {
			return fmt.Errorf("invalid or reserved file field name %q", name)
		}
		if _, ok := props[name]; ok {
			return fmt.Errorf("file field %q conflicts with a schema property", name)
		}
		if _, ok := relations[name]; ok {
			return fmt.Errorf("file field %q conflicts with a relation", name)
		}
	}
	return nil
}
