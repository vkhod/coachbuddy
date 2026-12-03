package invites

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coachbuddy/gateway-go/internal/migrations"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNormalize(t *testing.T) {
	for typed, want := range map[string]string{
		"7KQ2-M9XD-4TRB-HC0W":     "7KQ2M9XD4TRBHC0W",
		" 7kq2 m9xd 4trb hc0w ":   "7KQ2M9XD4TRBHC0W",
		"7KQ2-M9XD-4TRB-HCOW":     "7KQ2M9XD4TRBHC0W", // O read as 0
		"IL00-0000-0000-0000":     "1100000000000000", // I and L read as 1
		"7KQ2-M9XD-4TRB-HC0":      "",                 // too short
		"7KQ2-M9XD-4TRB-HC0WX":    "",                 // too long
		"7KQ2-M9XD-4TRB-HC0U":     "",                 // U is not in the alphabet
		"7KQ2-M9XD-4TRB-HC0W; --": "",
		"":                        "",
	} {
		if got := Normalize(typed); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", typed, got, want)
		}
	}
}

func TestNewCode_FormatAndAlphabet(t *testing.T) {
	seen := map[string]bool{}
	shape := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}(-[0-9A-HJKMNP-TV-Z]{4}){3}$`)
	for i := 0; i < 200; i++ {
		c, err := newCode()
		if err != nil {
			t.Fatal(err)
		}
		if f := Format(c); !shape.MatchString(f) || Normalize(f) != c {
			t.Fatalf("code %q formats as %q", c, f)
		}
		if seen[c] {
			t.Fatalf("repeated code %q", c)
		}
		seen[c] = true
	}
}

func TestStatus(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	cases := []struct {
		inv  Invite
		want string
	}{
		{Invite{ExpiresAt: future}, "open"},
		{Invite{ExpiresAt: past}, "expired"},
		{Invite{ExpiresAt: future, RevokedAt: &past}, "revoked"},
		{Invite{ExpiresAt: past, UsedAt: &past}, "used"},
	}
	for _, c := range cases {
		if got := c.inv.Status(now); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.inv, got, c.want)
		}
	}
}

// tempDatabase creates an empty database with the migrations applied on the
// GATEWAY_TEST_POSTGRES_DSN server (CI sets it) and drops it afterwards, so
// these tests never touch the schema the store integration tests reset.
func tempDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("GATEWAY_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set GATEWAY_TEST_POSTGRES_DSN to run the invite database tests")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "invtest_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	if err := migrations.Up(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// insertCoach adds a coach row inside tx, the way sign-up does after Redeem.
func insertCoach(t *testing.T, tx pgx.Tx, id, email string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(),
		`INSERT INTO coaches (id, email, password_hash, display_name) VALUES ($1, $2, 'x', 'Coach')`, id, email); err != nil {
		t.Fatal(err)
	}
}

func redeemAndCommit(t *testing.T, pool *pgxpool.Pool, code, email string) error {
	t.Helper()
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	id := uuid.NewString()
	if err := Redeem(ctx, tx, code, id); err != nil {
		return err
	}
	insertCoach(t, tx, id, email)
	return tx.Commit(ctx)
}

func TestDB_CreateRedeemOnce(t *testing.T) {
	pool := tempDatabase(t)
	ctx := context.Background()

	code, inv, err := Create(ctx, pool, DefaultTTL, "for Dana")
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(inv.ExpiresAt); d < DefaultTTL-time.Minute || d > DefaultTTL+time.Minute {
		t.Errorf("expiry %v, want about 7 days", d)
	}
	var stored []byte
	if err := pool.QueryRow(ctx, `SELECT code_hash FROM invite_codes WHERE id = $1`, inv.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte(Normalize(code))) || len(stored) != 32 {
		t.Errorf("only the SHA-256 of the code may be stored, got %d bytes", len(stored))
	}

	// Typed loosely: lower case, spaces instead of dashes.
	if err := redeemAndCommit(t, pool, strings.ToLower(strings.ReplaceAll(code, "-", " ")), "dana@box.com"); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if err := redeemAndCommit(t, pool, code, "eve@box.com"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second use: want ErrInvalid, got %v", err)
	}
	list, err := List(ctx, pool)
	if err != nil || len(list) != 1 || list[0].Status(time.Now()) != "used" || list[0].UsedBy != "dana@box.com" || list[0].Note != "for Dana" {
		t.Fatalf("list after use: %+v, %v", list, err)
	}

	// Deleting the coach keeps the invite as used.
	if _, err := pool.Exec(ctx, `DELETE FROM coaches`); err != nil {
		t.Fatal(err)
	}
	list, _ = List(ctx, pool)
	if list[0].Status(time.Now()) != "used" || list[0].UsedBy != "" {
		t.Errorf("after the coach is deleted: %+v", list[0])
	}
}

func TestDB_RollbackKeepsTheCodeOpen(t *testing.T) {
	pool := tempDatabase(t)
	ctx := context.Background()
	code, _, err := Create(ctx, pool, DefaultTTL, "")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Redeem(ctx, tx, code, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback(ctx) // sign-up failed after the code was taken
	if err := redeemAndCommit(t, pool, code, "a@box.com"); err != nil {
		t.Fatalf("code should still be open after a rollback: %v", err)
	}
}

func TestDB_ExpiredRevokedAndUnknown(t *testing.T) {
	pool := tempDatabase(t)
	ctx := context.Background()

	expired, inv, err := Create(ctx, pool, 24*time.Hour, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE invite_codes SET expires_at = NOW() - INTERVAL '1 second' WHERE id = $1`, inv.ID); err != nil {
		t.Fatal(err)
	}
	if err := redeemAndCommit(t, pool, expired, "a@box.com"); !errors.Is(err, ErrInvalid) {
		t.Errorf("expired: want ErrInvalid, got %v", err)
	}

	revoked, inv2, _ := Create(ctx, pool, DefaultTTL, "")
	got, err := Revoke(ctx, pool, inv2.ID[:8])
	if err != nil || got.ID != inv2.ID {
		t.Fatalf("revoke by id: %+v, %v", got, err)
	}
	if err := redeemAndCommit(t, pool, revoked, "b@box.com"); !errors.Is(err, ErrInvalid) {
		t.Errorf("revoked: want ErrInvalid, got %v", err)
	}
	if _, err := Revoke(ctx, pool, revoked); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoke twice: want ErrNotFound, got %v", err)
	}

	byCode, inv3, _ := Create(ctx, pool, DefaultTTL, "")
	if got, err := Revoke(ctx, pool, byCode); err != nil || got.ID != inv3.ID {
		t.Errorf("revoke by code: %+v, %v", got, err)
	}

	for _, typed := range []string{"0000-0000-0000-0000", "not a code", ""} {
		if err := redeemAndCommit(t, pool, typed, "c@box.com"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: want ErrInvalid, got %v", typed, err)
		}
	}

	if _, _, err := Create(ctx, pool, 91*24*time.Hour, ""); err == nil {
		t.Error("an expiry over 90 days must be refused")
	}
	if _, _, err := Create(ctx, pool, DefaultTTL, strings.Repeat("x", MaxNote+1)); err == nil {
		t.Error("a note over 120 characters must be refused")
	}
}

func TestDB_ConcurrentRedeemOnlyOneWins(t *testing.T) {
	pool := tempDatabase(t)
	ctx := context.Background()
	code, _, err := Create(ctx, pool, DefaultTTL, "")
	if err != nil {
		t.Fatal(err)
	}
	const n = 8
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				results <- err
				return
			}
			defer func() { _ = tx.Rollback(ctx) }()
			id := uuid.NewString()
			if err := Redeem(ctx, tx, code, id); err != nil {
				results <- err
				return
			}
			if _, err := tx.Exec(ctx, `INSERT INTO coaches (id, email, password_hash, display_name) VALUES ($1, $2, 'x', 'C')`,
				id, uuid.NewString()+"@box.com"); err != nil {
				results <- err
				return
			}
			results <- tx.Commit(ctx)
		}(i)
	}
	wins := 0
	for i := 0; i < n; i++ {
		err := <-results
		switch {
		case err == nil:
			wins++
		case !errors.Is(err, ErrInvalid):
			t.Errorf("unexpected error: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("%d sign-ups used one code, want exactly 1", wins)
	}
}

func TestRun_Commands(t *testing.T) {
	pool := tempDatabase(t)
	ctx := context.Background()
	var out bytes.Buffer

	if err := Run(ctx, pool, []string{"list"}, &out); err != nil || !strings.Contains(out.String(), "No invites yet.") {
		t.Fatalf("empty list: %q, %v", out.String(), err)
	}
	out.Reset()
	if err := Run(ctx, pool, []string{"create", "-count", "2", "-days", "3", "-note", "for Dana"}, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	codeLine := regexp.MustCompile(`^([0-9A-Z]{4}(-[0-9A-Z]{4}){3})  expires \d{4}-\d\d-\d\d \d\d:\d\d UTC  id ([0-9a-f]{8})$`)
	if len(lines) != 2 || !codeLine.MatchString(lines[0]) {
		t.Fatalf("create output: %q", out.String())
	}
	firstID := codeLine.FindStringSubmatch(lines[0])[3]

	out.Reset()
	if err := Run(ctx, pool, []string{"revoke", firstID}, &out); err != nil || !strings.HasPrefix(out.String(), "Revoked invite "+firstID) {
		t.Fatalf("revoke: %q, %v", out.String(), err)
	}
	out.Reset()
	if err := Run(ctx, pool, []string{"list"}, &out); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "revoked") || !strings.Contains(s, "open") || strings.Count(s, "for Dana") != 2 {
		t.Errorf("list: %q", s)
	}

	for _, bad := range [][]string{nil, {"frobnicate"}, {"create", "extra"}, {"create", "-days"}, {"revoke"}, {"list", "x"}} {
		if err := Run(ctx, pool, bad, &out); !errors.Is(err, ErrUsage) {
			t.Errorf("%v: want ErrUsage, got %v", bad, err)
		}
	}
	if err := Run(ctx, pool, []string{"create", "-count", "21"}, &out); err == nil || errors.Is(err, ErrUsage) {
		t.Errorf("count 21: want a range error, got %v", err)
	}
	if err := Run(ctx, pool, []string{"create", "-days", "0"}, &out); err == nil {
		t.Error("days 0 must be refused")
	}
}
