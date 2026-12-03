// Package invites holds the invite codes that sign-up requires (Phase 5 step
// 2). Codes are created on the server with "gateway invite create"; there is
// no HTTP route that creates, lists or revokes them.
//
// A code is 16 characters of Crockford base32 (80 random bits), shown in
// groups of four: "7KQ2-M9XD-4TRB-HC0W". Only its SHA-256 hash is stored.
// Typing is forgiving: case, spaces and dashes do not matter, and O, I and L
// are read as 0, 1 and 1.
package invites

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	// DefaultTTL is how long a new code is good for when no -days is given.
	DefaultTTL = 7 * 24 * time.Hour
	// MaxTTL is the longest expiry the command accepts.
	MaxTTL = 90 * 24 * time.Hour
	// MaxNote is the longest note, in characters (the column is VARCHAR(120)).
	MaxNote = 120

	codeLen  = 16
	hintLen  = 4
	alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ" // Crockford base32
)

// ErrInvalid is returned for a code that is unknown, used, revoked or
// expired. The four cases get the same error on purpose, so the sign-up
// answer does not tell a guesser which codes exist.
var ErrInvalid = errors.New("invite code is not valid, already used or expired")

// ErrNotFound is returned by Revoke when no single open invite matches.
var ErrNotFound = errors.New("no open invite matches")

// DB is what this package needs from Postgres: a *pgxpool.Pool or a pgx.Tx.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Invite is one row as the list command shows it. The code itself is never
// read back; it is shown once, when it is created.
type Invite struct {
	ID        string
	Hint      string
	Note      string
	CreatedAt time.Time
	ExpiresAt time.Time
	RevokedAt *time.Time
	UsedAt    *time.Time
	UsedBy    string // the coach's email, empty if not used or the coach was deleted
}

// Status is "open", "used", "revoked" or "expired", as of now.
func (i Invite) Status(now time.Time) string {
	switch {
	case i.UsedAt != nil:
		return "used"
	case i.RevokedAt != nil:
		return "revoked"
	case !now.Before(i.ExpiresAt):
		return "expired"
	default:
		return "open"
	}
}

// Normalize turns what a coach typed into the canonical 16 characters, or
// returns "" if it cannot be a code.
func Normalize(typed string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(typed) {
		switch r {
		case ' ', '-', '\t':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(alphabet, r) {
			return ""
		}
		b.WriteRune(r)
	}
	if b.Len() != codeLen {
		return ""
	}
	return b.String()
}

// Format shows a canonical code in groups of four.
func Format(code string) string {
	var parts []string
	for i := 0; i < len(code); i += 4 {
		parts = append(parts, code[i:min(i+4, len(code))])
	}
	return strings.Join(parts, "-")
}

func hash(code string) []byte {
	h := sha256.Sum256([]byte(code))
	return h[:]
}

func newCode() (string, error) {
	buf := make([]byte, codeLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	// 256 is a multiple of 32, so taking each byte modulo 32 is uniform.
	for i, b := range buf {
		buf[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(buf), nil
}

// Create stores a new code good for ttl and returns it formatted for
// display, with its row.
func Create(ctx context.Context, db DB, ttl time.Duration, note string) (string, Invite, error) {
	if ttl <= 0 || ttl > MaxTTL {
		return "", Invite{}, fmt.Errorf("expiry must be between 1 and %d days", int(MaxTTL.Hours()/24))
	}
	note = strings.TrimSpace(note)
	if len([]rune(note)) > MaxNote {
		return "", Invite{}, fmt.Errorf("note is longer than %d characters", MaxNote)
	}
	code, err := newCode()
	if err != nil {
		return "", Invite{}, err
	}
	inv := Invite{Hint: code[codeLen-hintLen:], Note: note}
	err = db.QueryRow(ctx, `
		INSERT INTO invite_codes (code_hash, hint, note, expires_at)
		VALUES ($1, $2, $3, NOW() + make_interval(secs => $4))
		RETURNING id, created_at, expires_at
	`, hash(code), inv.Hint, note, ttl.Seconds()).Scan(&inv.ID, &inv.CreatedAt, &inv.ExpiresAt)
	if err != nil {
		return "", Invite{}, fmt.Errorf("create invite: %w", err)
	}
	return Format(code), inv, nil
}

// Redeem marks an open code as used by coachID. It must run in the same
// transaction that creates the coach, so a failed sign-up leaves the code
// open. The row lock taken by the UPDATE makes a second sign-up with the same
// code wait, then find it used.
func Redeem(ctx context.Context, tx pgx.Tx, typed, coachID string) error {
	code := Normalize(typed)
	if code == "" {
		return ErrInvalid
	}
	tag, err := tx.Exec(ctx, `
		UPDATE invite_codes SET used_at = NOW(), used_by = $2
		WHERE code_hash = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > NOW()
	`, hash(code), coachID)
	if err != nil {
		return fmt.Errorf("redeem invite: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrInvalid
	}
	return nil
}

// List returns the invites, newest first.
func List(ctx context.Context, db DB) ([]Invite, error) {
	rows, err := db.Query(ctx, `
		SELECT i.id, i.hint, i.note, i.created_at, i.expires_at, i.revoked_at, i.used_at, COALESCE(c.email, '')
		FROM invite_codes i LEFT JOIN coaches c ON c.id = i.used_by
		ORDER BY i.created_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("list invites: %w", err)
	}
	defer rows.Close()
	var out []Invite
	for rows.Next() {
		var i Invite
		if err := rows.Scan(&i.ID, &i.Hint, &i.Note, &i.CreatedAt, &i.ExpiresAt, &i.RevokedAt, &i.UsedAt, &i.UsedBy); err != nil {
			return nil, fmt.Errorf("list invites: %w", err)
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// Revoke closes one open invite, named by its code or by the start of its id
// as List shows it (at least 8 characters).
func Revoke(ctx context.Context, db DB, ref string) (Invite, error) {
	ref = strings.TrimSpace(ref)
	var tries []struct {
		where string
		arg   any
	}
	if code := Normalize(ref); code != "" {
		tries = append(tries, struct {
			where string
			arg   any
		}{"code_hash = $1", hash(code)})
	}
	if len(ref) >= 8 && isHexOrDash(ref) {
		tries = append(tries, struct {
			where string
			arg   any
		}{"id::text LIKE $1 || '%'", strings.ToLower(ref)})
	}
	if len(tries) == 0 {
		return Invite{}, fmt.Errorf("%q is neither a code nor an invite id", ref)
	}
	for _, t := range tries {
		rows, err := db.Query(ctx, `SELECT id FROM invite_codes WHERE `+t.where+
			` AND used_at IS NULL AND revoked_at IS NULL LIMIT 2`, t.arg)
		if err != nil {
			return Invite{}, fmt.Errorf("revoke invite: %w", err)
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return Invite{}, fmt.Errorf("revoke invite: %w", err)
		}
		if len(ids) > 1 {
			return Invite{}, fmt.Errorf("%q matches more than one open invite; give more of the id", ref)
		}
		if len(ids) == 0 {
			continue
		}
		var i Invite
		err = db.QueryRow(ctx, `
			UPDATE invite_codes SET revoked_at = NOW()
			WHERE id = $1 AND used_at IS NULL AND revoked_at IS NULL
			RETURNING id, hint, note, created_at, expires_at, revoked_at
		`, ids[0]).Scan(&i.ID, &i.Hint, &i.Note, &i.CreatedAt, &i.ExpiresAt, &i.RevokedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return Invite{}, ErrNotFound // used or revoked in between
		}
		if err != nil {
			return Invite{}, fmt.Errorf("revoke invite: %w", err)
		}
		return i, nil
	}
	return Invite{}, ErrNotFound
}

func isHexOrDash(s string) bool {
	for _, r := range strings.ToLower(s) {
		if !(r == '-' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}
