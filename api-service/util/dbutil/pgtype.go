package dbutil

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/util/validation"
)

const pgCodeUniqueViolation = "23505"

// ParsePgUUID validates and parses a canonical UUID string into a pgtype.UUID.
func ParsePgUUID(raw string) (pgtype.UUID, bool) {
	if !validation.IsValidUUID(raw) {
		return pgtype.UUID{}, false
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

// ParsePgUUIDOptional parses raw into a pgtype.UUID, returning (zero, false) when raw is empty or invalid.
func ParsePgUUIDOptional(raw string) (pgtype.UUID, bool) {
	if raw == "" {
		return pgtype.UUID{}, false
	}
	return ParsePgUUID(raw)
}

// UUIDString formats a valid pgtype.UUID as a canonical string, or returns "" when invalid.
func UUIDString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

// UUIDPtr returns a pointer to the canonical UUID string when valid, or nil otherwise.
func UUIDPtr(u pgtype.UUID) *string {
	if !u.Valid {
		return nil
	}
	s := uuid.UUID(u.Bytes).String()
	return &s
}

// TextPtr returns a pointer to t.String when valid, or nil otherwise.
func TextPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

// TextFromPtr converts a nullable string pointer into a pgtype.Text.
func TextFromPtr(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *p, Valid: true}
}

// Int2Ptr returns a pointer to int(n.Int16) when valid, or nil otherwise.
func Int2Ptr(n pgtype.Int2) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int16)
	return &v
}

// TimestamptzPtr returns a pointer to t.Time.UTC() when valid, or nil otherwise.
func TimestamptzPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

// TimestamptzFromPtr converts a nullable time.Time pointer into a UTC pgtype.Timestamptz.
func TimestamptzFromPtr(p *time.Time) pgtype.Timestamptz {
	if p == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: p.UTC(), Valid: true}
}

// IsUniqueViolation reports whether err is a Postgres 23505 unique constraint violation.
func IsUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgCodeUniqueViolation
}
