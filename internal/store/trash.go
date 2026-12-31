package store

import "time"

// TrashQuery scopes all operations to one root entity and, when enabled, one tenant.
// After is the cursor returned by the previous page. With ReadEnabled, a list also
// says which roots satisfy the Read rule.
type TrashQuery struct {
	Schema      EntitySchema
	Tenant      string
	Access      *Access
	Read        *Access
	ReadEnabled bool
	After       string
	Limit       int
}

type TrashRoot struct {
	Record
	GroupID              string
	DeletedAt, ExpiresAt time.Time
	Readable             bool
}

type TrashPage struct {
	Roots []TrashRoot
	Next  string
}
