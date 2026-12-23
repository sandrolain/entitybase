package store

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrReferenced = errors.New("referenced")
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
type Store interface {
	Ping(context.Context) error
	Close() error
	WithTx(context.Context, func(Tx) error) error
	ListAudit(context.Context, int) ([]AuditEntry, error)
}
type Tx interface {
	AppendAudit(context.Context, AuditEntry) error
}
