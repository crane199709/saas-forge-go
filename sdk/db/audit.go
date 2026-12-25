package db

import (
	"context"
	"errors"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

// ErrMissingActor indicates that no authenticated principal or explicit audit
// actor is present in the request context.
var ErrMissingActor = errors.New("db: missing audit actor in context")

// AuditColumns carries the five standard entity audit columns defined in
// ADR-0006 for explicit maintenance in sqlc / hand-written SQL.
type AuditColumns struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	CreatedBy string
	UpdatedBy string
	Deleted   bool
}

// UpdateAudit carries the columns updated on every logical modification.
type UpdateAudit struct {
	UpdatedAt time.Time
	UpdatedBy string
}

// SoftDeleteAudit carries the columns updated on every logical deletion.
type SoftDeleteAudit struct {
	UpdatedAt time.Time
	UpdatedBy string
	Deleted   bool
}

// NewCreateAudit constructs standard audit column values for INSERT statements
// using the actor bound to ctx. Pass an optional fixed timestamp for
// deterministic tests; otherwise time.Now().UTC() is used.
func NewCreateAudit(ctx context.Context, now ...time.Time) (AuditColumns, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return AuditColumns{}, ErrMissingActor
	}
	ts := resolveTimestamp(now)
	return AuditColumns{
		CreatedAt: ts,
		UpdatedAt: ts,
		CreatedBy: actor,
		UpdatedBy: actor,
		Deleted:   false,
	}, nil
}

// NewUpdateAudit constructs standard audit column values for UPDATE statements.
func NewUpdateAudit(ctx context.Context, now ...time.Time) (UpdateAudit, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return UpdateAudit{}, ErrMissingActor
	}
	return UpdateAudit{
		UpdatedAt: resolveTimestamp(now),
		UpdatedBy: actor,
	}, nil
}

// NewSoftDeleteAudit constructs standard audit column values for logical delete
// UPDATE statements (setting deleted = true).
func NewSoftDeleteAudit(ctx context.Context, now ...time.Time) (SoftDeleteAudit, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return SoftDeleteAudit{}, ErrMissingActor
	}
	return SoftDeleteAudit{
		UpdatedAt: resolveTimestamp(now),
		UpdatedBy: actor,
		Deleted:   true,
	}, nil
}

func resolveTimestamp(now []time.Time) time.Time {
	if len(now) > 0 && !now[0].IsZero() {
		return now[0].UTC()
	}
	return time.Now().UTC()
}
