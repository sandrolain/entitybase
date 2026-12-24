package store

import "time"

// TrashQuery scopes all operations to one root entity and, when enabled, one tenant.
// After is the cursor returned by the previous page.
type TrashQuery struct {
	Schema EntitySchema
	Tenant string
	Access *Access
	After  string
	Limit  int
}

type TrashRoot struct {
	Record
	GroupID              string
	DeletedAt, ExpiresAt time.Time
}

type TrashPage struct {
	Roots []TrashRoot
	Next  string
}
