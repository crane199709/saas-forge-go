// Package db provides PostgreSQL 17 runtime pool helpers, embedded goose
// migration execution using a dedicated migrator account, application-side
// UUIDv7 generation, standard audit column helpers, and TenantTx transactional
// RLS context binding.
package db

import (
	"fmt"

	"github.com/google/uuid"
)

// NewUUIDv7 generates a time-ordered RFC 9562 UUIDv7 identifier.
func NewUUIDv7() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("db: generate uuidv7: %w", err)
	}
	return id, nil
}

// MustUUIDv7 generates a UUIDv7 and panics if the system entropy source fails.
func MustUUIDv7() uuid.UUID {
	id, err := NewUUIDv7()
	if err != nil {
		panic(err)
	}
	return id
}

// ParseUUID validates and parses a canonical UUID string.
func ParseUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("db: parse uuid %q: %w", raw, err)
	}
	return id, nil
}
