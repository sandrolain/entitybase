package store

import (
	"context"
	"errors"
	"time"

	"github.com/sandrolain/entitybase/internal/query"
)

// DeleteRecordLimit counts the records that one write can delete, cascades included.
const DeleteRecordLimit = 10000

type deleteBudgetKey struct{}

// WithDeleteBudget makes all the deletes of a context share one limit.
func WithDeleteBudget(ctx context.Context) context.Context {
	left := DeleteRecordLimit
	return context.WithValue(ctx, deleteBudgetKey{}, &left)
}

// DeleteBudget returns the records that can still be deleted.
func DeleteBudget(ctx context.Context) *int {
	if left, ok := ctx.Value(deleteBudgetKey{}).(*int); ok {
		return left
	}
	left := DeleteRecordLimit
	return &left
}

var (
	ErrNotFound      = errors.New("not found")
	ErrGone          = errors.New("gone")
	ErrConflict      = errors.New("conflict")
	ErrInvalidCursor = errors.New("invalid cursor")
	// ErrInvalidSearch covers unsearchable entities, texts and a requested sort.
	ErrInvalidSearch   = errors.New("invalid search: it needs search fields, no sort, and a word or 3 characters")
	ErrReferenced      = errors.New("referenced")
	ErrInvalidRelation = errors.New("invalid relation")
	ErrUniqueViolation = errors.New("unique constraint violation")
)

type UniqueViolation struct{ Fields []string }

func (e *UniqueViolation) Error() string { return ErrUniqueViolation.Error() }
func (e *UniqueViolation) Unwrap() error { return ErrUniqueViolation }

type DuplicateGroup struct {
	Fields []string `json:"fields"`
	IDs    []string `json:"ids"`
}

type AuditEntry struct {
	ID         string
	Action     string
	Entity     string
	EntityID   string
	Actor      string
	OccurredAt time.Time
	Details    string
}

// Delivery is a webhook event waiting for delivery or a failed attempt.
type Delivery struct {
	ID, Entity, Webhook, Event, RecordID, TenantID string
	Revision                                       int
	Data                                           []byte
	OccurredAt                                     time.Time
	Attempts                                       int
	NextAttempt                                    time.Time
	Status                                         string
	LastError                                      string
}

// Field describes a document property available to queries.
type Field struct{ Name, Kind string }
type EntitySchema struct {
	Name    string
	Fields  []Field
	Indexes [][]string
	// FoldIndexes lists the string fields with a case insensitive index.
	FoldIndexes []string
	// SearchFields lists the string fields covered by text search.
	SearchFields   []string
	Unique         [][]string
	Relations      map[string]Relation
	TenantScoped   bool
	TrashRetention time.Duration
}

type Relation struct{ Entity, Kind, OnDelete string }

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
	// Seq identifies the last committed change when read outside a write transaction.
	Seq int64 `json:"-"`
}

// Tombstone records a deletion. Data is cleared when its trash entry is removed.
type Tombstone struct {
	Seq                        int64
	Entity, RecordID, TenantID string
	Data                       []byte
	DeletedAt                  time.Time
	// InTrash is true while the record can be restored.
	InTrash bool
}

// Access restricts records by tenant and a rule evaluated against the caller.
// Related operands use the source schema relations and match within the record tenant.
// A nil Rule imposes no rule condition.
type Access struct {
	Rule            *query.Rule
	Subject, Tenant string
	Roles           []string
	Deny            bool
}

// FindQuery requests a keyset page. Count includes all matching records before pagination.
// Search is a text query over the search fields, ordered by relevance.
type Search struct {
	Text string
	// Substring matches any part of the text instead of whole words.
	Substring bool
}
type FindQuery struct {
	Search *Search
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

// ChangePosition orders feed entries by effective sequence and then record ID.
type ChangePosition struct {
	Seq int64
	ID  string
}

// ChangesQuery selects one entity and one tenant. An empty tenant selects
// records without a tenant. Since is exclusive (zero requests a full sync unless Incremental is set).
// W is inclusive (zero captures the snapshot's current change counter).
// After is an exclusive position within the window. Limit defaults to 100 and
// is capped at 200. More signals that a page ended before the window was exhausted.
type ChangesQuery struct {
	Schema EntitySchema
	Access *Access
	Tenant string
	Since  int64
	// Incremental distinguishes an incremental request from an empty baseline.
	Incremental bool
	W           int64
	After       ChangePosition
	Limit       int
}

// Change is an upsert when Record is non-nil, or a remove carrying only its position.
type Change struct {
	ChangePosition
	Record *Record
}

type ChangesPage struct {
	Changes []Change
	W       int64
	More    bool
}

type SyncState struct {
	HMACSecret [32]byte
}

// SecretRecipient holds the key of a secret, encrypted for one recipient.
type SecretRecipient struct {
	ID         string
	WrappedKey []byte
}

// Secret is an encrypted value stored apart from the data of its record.
type Secret struct {
	Entity, RecordID, TenantID, Field, Mode string
	Version                                 int
	Ciphertext                              []byte
	UpdatedAt                               time.Time
	Recipients                              []SecretRecipient
}

// SecretInfo tells that a secret is set, without its value.
type SecretInfo struct {
	Field      string
	UpdatedAt  time.Time
	Mode       string
	Recipients []string
}

type Store interface {
	FireSchedules(context.Context, time.Time, int) (int, error)
	DueDeliveries(context.Context, time.Time, int) ([]Delivery, error)
	PendingDeliveries(context.Context) (int64, error)
	CompleteDelivery(context.Context, string) error
	FailDelivery(context.Context, string, string, time.Time, bool) error
	ListDeliveries(context.Context, string, int) ([]Delivery, error)
	ListDeliveriesForTenant(context.Context, string, int, *string) ([]Delivery, error)
	RetryDelivery(context.Context, string) error
	RetryDeliveryForTenant(context.Context, string, *string) error
	PurgeDeliveries(context.Context, time.Time) error
	ListFiles(context.Context, string, string) ([]File, error)
	ListSecrets(context.Context, string, string) ([]SecretInfo, error)
	// SecretRecipients returns recipients used by server-encrypted secrets.
	SecretRecipients(context.Context) ([]string, error)
	GetFile(context.Context, string, string, string) (File, error)
	ExistingFiles(context.Context, []string) (map[string]bool, error)
	ListTrash(context.Context, TrashQuery) (TrashPage, error)
	ReadSnapshot(context.Context, func(ReadSnapshot) error) error
	ListEntities(context.Context) ([]EntityVersion, error)
	GetEntity(context.Context, string) (EntityVersion, error)
	GetEntityVersion(context.Context, string, int) (EntityVersion, error)
	GetRecord(context.Context, string, string) (Record, error)
	GetVisibleRecord(context.Context, EntitySchema, string, *Access) (Record, error)
	GetVisibleRecords(context.Context, EntitySchema, []string, *Access) (map[string]Record, error)
	Find(context.Context, FindQuery) (Page, error)
	// Explain returns the plan of a list query without running it.
	Explain(context.Context, FindQuery) ([]string, error)
	ListChanges(context.Context, ChangesQuery) (ChangesPage, error)
	GetSyncState(context.Context) (SyncState, error)
	// FindInvalid returns invalid records, optionally restricted to the given tenant. A nil tenant includes all tenants; a non-nil tenant includes only that tenant.
	FindInvalid(context.Context, string, int, string, *string) (Page, error)
	// ScanRecords visits a consistent read-only snapshot.
	ScanRecords(context.Context, string, func(Record) error) error
	Ping(context.Context) error
	Close() error
	WithTx(context.Context, func(Tx) error) error
	ListAudit(context.Context, int) ([]AuditEntry, error)
	AppendAudit(context.Context, AuditEntry) error
}

// ReadSnapshot provides a consistent, read-only view for a group of reads.
type ReadSnapshot interface {
	ListFiles(context.Context, string, string) ([]File, error)
	ListSecrets(context.Context, string, string) ([]SecretInfo, error)
	GetFile(context.Context, string, string, string) (File, error)
	ListTrash(context.Context, TrashQuery) (TrashPage, error)
	GetEntity(context.Context, string) (EntityVersion, error)
	GetVisibleRecord(context.Context, EntitySchema, string, *Access) (Record, error)
	// Match reports whether an existing record satisfies access in this snapshot.
	Match(context.Context, EntitySchema, string, *Access, []byte) (bool, error)
	GetVisibleRecords(context.Context, EntitySchema, []string, *Access) (map[string]Record, error)
	Find(context.Context, FindQuery) (Page, error)
	Explain(context.Context, FindQuery) ([]string, error)
	ListChanges(context.Context, ChangesQuery) (ChangesPage, error)
	GetSyncState(context.Context) (SyncState, error)
}
type Tx interface {
	ListFiles(context.Context, string, string) ([]File, error)
	ListSecrets(context.Context, string, string) ([]SecretInfo, error)
	GetSecret(context.Context, string, string, string) (Secret, error)
	// SetSecret replaces the value and all its recipients.
	SetSecret(context.Context, Secret) error
	RemoveSecret(context.Context, string, string, string) error
	// CountSecrets counts the values of an entity field, trash included. A nil tenant includes all tenants.
	CountSecrets(context.Context, string, string, *string) (int, error)
	CountSecretsByMode(context.Context, string, string, string) (int, error)
	CountClientSecretsWithoutRecipient(context.Context, string, string, string) (int, error)
	RemoveSecretField(context.Context, string, string) (int, error)
	// ScanSecrets visits every secret without its Ciphertext, in bounded batches. The callback may write.
	ScanSecrets(context.Context, func(Secret) error) error
	ReplaceSecretRecipient(context.Context, Secret, string, SecretRecipient) error
	GetFile(context.Context, string, string, string) (File, error)
	AddFile(context.Context, File) error
	RemoveFile(context.Context, string, string, string) error
	ListEntities(context.Context) ([]EntityVersion, error)
	SyncIndexes(context.Context, EntitySchema) error
	ValidateEntityChanges(context.Context, []EntitySchema) error
	// FindUniqueDuplicates returns duplicate groups up to limit. A nil tenant includes all tenants;
	// a non-nil tenant filters groups to that tenant before applying the limit. An empty tenant returns no groups.
	FindUniqueDuplicates(context.Context, EntitySchema, int, *string) ([]DuplicateGroup, error)
	// HasUniqueDuplicatesOutsideTenant reports whether duplicates exist outside tenant.
	HasUniqueDuplicatesOutsideTenant(context.Context, EntitySchema, string) (bool, error)
	PublishEntity(context.Context, EntitySchema, []byte, string, string) (int, error)
	SetEntityStatus(context.Context, string, string) error
	GetEntity(context.Context, string) (EntityVersion, error)
	GetEntityVersion(context.Context, string, int) (EntityVersion, error)
	InsertRecord(context.Context, string, Record) error
	// CheckCreate returns an existing matching record, ErrGone for a deleted matching
	// record, ErrConflict for an occupied ID, or ErrNotFound for an unused ID.
	CheckCreate(context.Context, string, string, [32]byte) (Record, error)
	InsertCreateFingerprint(context.Context, string, string, [32]byte) error
	// MatchProposed evaluates access against an unwritten document and its tenant.
	MatchProposed(ctx context.Context, schema EntitySchema, tenant string, data []byte, access *Access, old []byte) (bool, error)
	// Match reports whether an existing record satisfies access. Old references use the supplied JSON when non-nil.
	Match(context.Context, EntitySchema, string, *Access, []byte) (bool, error)
	// MatchReference checks existence, optional exact tenant equality, and optional read access.
	// A non-nil pointer to an empty tenant matches records without a tenant.
	MatchReference(ctx context.Context, schema EntitySchema, id string, tenant *string, access *Access) (bool, error)
	GetRecord(context.Context, string, string) (Record, error)
	GetVisibleRecord(context.Context, EntitySchema, string, *Access) (Record, error)
	GetVisibleRecords(context.Context, EntitySchema, []string, *Access) (map[string]Record, error)
	// UpdateRecord increments the stored revision and preserves the creation timestamp.
	UpdateRecord(context.Context, string, Record, int) error
	// DeleteRecord applies incoming relations from the active definitions. It
	// returns ErrReferenced for an external restrict reference and ErrConflict
	// for a revision mismatch or a deletion exceeding 10000 records.
	DeleteRecord(context.Context, EntitySchema, string, int) error
	ListTrash(context.Context, TrashQuery) (TrashPage, error)
	GetTrashRoot(context.Context, TrashQuery, string) (TrashRoot, error)
	RestoreTrash(context.Context, TrashQuery, string) error
	PurgeTrash(context.Context, TrashQuery, string) error
	// ListTombstones returns deletions for an entity strictly after the supplied sequence, in sequence order.
	ListTombstones(context.Context, string, int64) ([]Tombstone, error)
	// ScanRecords visits records in ID order in bounded batches.
	ScanRecords(context.Context, string, func(Record) error) error
	SetRecordInvalid(context.Context, string, string, int) error
	AppendAudit(context.Context, AuditEntry) error
}
