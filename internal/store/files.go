package store

import "time"

// File stores metadata for a file attached to a live or trashed record.
type File struct {
	ID, Entity, RecordID, Field, Name, ContentType string
	Size                                           int64
	SHA256                                         string
	CreatedAt                                      time.Time
}
