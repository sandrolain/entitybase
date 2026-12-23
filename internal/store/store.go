package store

import (
	"context"
	"errors"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("conflict")
	ErrInvalidCursor = errors.New("invalid cursor")
	ErrReferenced    = errors.New("referenced")
)

type AuditEntry struct {
	ID         string
	Action     string
	Entity     string
	EntityID   string
	Actor      string
	OccurredAt time.Time
	Details    string
}

// Field describes a document property available to queries.
type Field struct{ Name, Kind string }
type EntitySchema struct {
	Name    string
	Fields  []Field
	Indexes []string
}

// EntityVersion contains a published definition and the current entity status.
type EntityVersion struct {
	Name         string
	Version      int
	Status       string
	Definition   []byte
	Hash, Author string
	CreatedAt    time.Time
}
type Record struct {
	ID, TenantID            string
	Revision, SchemaVersion int
	Data                    []byte
	CreatedAt, UpdatedAt    time.Time
	InvalidSince            int
}

// Access restricts records by tenant and a rule evaluated against the caller.
// A nil Rule imposes no rule condition.
type Access struct {
	Rule            *query.Rule
	Subject, Tenant string
	Roles           []string
	Deny            bool
}

// FindQuery requests a keyset page. Count includes all matching records before pagination.
type FindQuery struct {
	Schema EntitySchema
	Filter *query.Filter
	Access *Access
	Sort   []query.SortKey
	Limit  int
	Cursor string
	Count  bool
}
type Page struct {
	Records    []Record
	NextCursor string
	Total      *int
}
type Store interface {
	ListEntities(context.Context) ([]EntityVersion, error)
	GetEntity(context.Context, string) (EntityVersion, error)
	GetEntityVersion(context.Context, string, int) (EntityVersion, error)
	GetRecord(context.Context, string, string) (Record, error)
	GetVisibleRecord(context.Context, EntitySchema, string, *Access) (Record, error)
	Find(context.Context, FindQuery) (Page, error)
	FindInvalid(context.Context, string, int, string) (Page, error)
	// ScanRecords visits a consistent read-only snapshot.
	ScanRecords(context.Context, string, func(Record) error) error
	Ping(context.Context) error
	Close() error
	WithTx(context.Context, func(Tx) error) error
	ListAudit(context.Context, int) ([]AuditEntry, error)
	AppendAudit(context.Context, AuditEntry) error
}
type Tx interface {
	PublishEntity(context.Context, EntitySchema, []byte, string, string) (int, error)
	SetEntityStatus(context.Context, string, string) error
	GetEntity(context.Context, string) (EntityVersion, error)
	InsertRecord(context.Context, string, Record) error
	// Match reports whether an existing record satisfies access. Old references use the supplied JSON when non-nil.
	Match(context.Context, EntitySchema, string, *Access, []byte) (bool, error)
	GetRecord(context.Context, string, string) (Record, error)
	GetVisibleRecord(context.Context, EntitySchema, string, *Access) (Record, error)
	// UpdateRecord increments the stored revision and preserves the creation timestamp.
	UpdateRecord(context.Context, string, Record, int) error
	DeleteRecord(context.Context, string, string, int) error
	// ScanRecords visits records in ID order in bounded batches.
	ScanRecords(context.Context, string, func(Record) error) error
	SetRecordInvalid(context.Context, string, string, int) error
	AppendAudit(context.Context, AuditEntry) error
}
