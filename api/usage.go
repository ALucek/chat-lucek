package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	budgetWindow = 24 * time.Hour
	runTimeout   = time.Hour // Match the Cloud Run request timeout.
)

// tokenUsage is the prompt/completion token count for one completed LLM call.
type tokenUsage struct {
	Prompt     int `json:"input"`
	Completion int `json:"output"`
}

// reserveRun returns zero when the inbox has spent its budget. The lock
// covers admission only. Other instances see the mark while the reply streams.
func (c *Chat) reserveRun(ctx context.Context, subject []byte, owner bool) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		// Take the lock in a separate statement so the count gets a fresh snapshot.
		if _, err := tx.Exec(ctx, `select pg_advisory_xact_lock($1)`, int64(binary.BigEndian.Uint64(subject))); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `insert into usage_marks (subject_hash, reserved_until)
			select $1, now() + $5::interval
			where $2 or (select count(*) from usage_marks
				where subject_hash = $1 and created_at > now() - $4::interval
				and (reserved_until is null or reserved_until > now())) < $3
			returning id`, subject, owner, c.runsBudget, budgetWindow, runTimeout+5*time.Minute).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return id, err
}

// A disconnected client cancels the request context. Cleanup still needs to run.
func (c *Chat) releaseRun(id int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.pool.Exec(ctx, `delete from usage_marks where id = $1 and reserved_until is not null`, id); err != nil {
		slog.Warn("release run reservation", "err", err)
	}
}

// subjectHash is a stable per-user key that survives account deletion.
func subjectHash(secret []byte, googleSub string) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(googleSub))
	return mac.Sum(nil)
}

// countMarks counts a subject's run marks since a time.
func countMarks(ctx context.Context, pool *pgxpool.Pool, subject []byte, since time.Time) (int, error) {
	var n int
	err := pool.QueryRow(ctx,
		`select count(*) from usage_marks where subject_hash = $1 and created_at > $2 and reserved_until is null`,
		subject, since).Scan(&n)
	return n, err
}

// runsUsed counts a user's marks in the window, resolving their subject hash.
func runsUsed(ctx context.Context, pool *pgxpool.Pool, secret []byte, userID int64, since time.Time) (int, error) {
	var email string
	if err := pool.QueryRow(ctx,
		`select email from users where id = $1`, userID).Scan(&email); err != nil {
		return 0, err
	}
	return countMarks(ctx, pool, subjectHash(secret, canonicalizeEmail(email)), since)
}

// Usage reports the caller's rolling-24h run count against the daily budget.
func (c *Chat) Usage(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFromContext(r.Context())
	used, err := runsUsed(r.Context(), c.pool, c.usageSecret, userID, time.Now().Add(-budgetWindow))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "usage check failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"used": used, "budget": c.runsBudget})
}
