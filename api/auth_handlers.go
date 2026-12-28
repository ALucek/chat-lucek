package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

const refreshTokenTTL = 30 * 24 * time.Hour

const refreshCookieName = "refresh_token"

// refreshCookie builds the cookie: Path=/api, SameSite=Strict (auth only).
func refreshCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     refreshCookieName,
		Value:    value,
		Path:     "/api",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	}
}

func (a *Auth) Refresh(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(refreshCookieName)
	if err != nil || c.Value == "" {
		writeError(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	a.issueTokens(w, r, 0, hashToken(c.Value))
}

const insertRefresh = `insert into refresh_tokens (token_hash, user_id, family_id, expires_at) values ($1, $2, $3, $4)`

// rotate replaces a token, or ends the family on logout (no replacement)
// or replay. A zero user ID means no new session was issued.
func (a *Auth) rotate(ctx context.Context, old, replacement string) (int64, error) {
	var issued int64
	err := pgx.BeginFunc(ctx, a.pool, func(tx pgx.Tx) error {
		// Serialize session changes for this user. Read token state in the
		// next statement so a concurrent rotation's successor is visible.
		var uid int64
		var family string
		err := tx.QueryRow(ctx, `select u.id, t.family_id
			from users u join refresh_tokens t on t.user_id = u.id
			where t.token_hash = $1 and t.expires_at > now() for update of u`, old).Scan(&uid, &family)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}

		if replacement != "" {
			tag, err := tx.Exec(ctx, `update refresh_tokens set revoked = true
				where token_hash = $1 and not revoked`, old)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				issued = uid
				_, err = tx.Exec(ctx, insertRefresh, replacement, uid, family, time.Now().Add(refreshTokenTTL))
				return err
			}
		}
		_, err = tx.Exec(ctx, `delete from refresh_tokens where user_id = $1 and family_id = $2`, uid, family)
		return err
	})
	return issued, err
}

func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(refreshCookieName); err == nil && c.Value != "" {
		if _, err := a.rotate(r.Context(), hashToken(c.Value), ""); err != nil {
			writeError(w, http.StatusServiceUnavailable, "could not end session")
			return
		}
	}
	http.SetCookie(w, refreshCookie("", -1)) // clear it
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) Me(w http.ResponseWriter, r *http.Request) {
	userID, ok := userIDFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	var email string
	if err := a.pool.QueryRow(r.Context(),
		`select email from users where id = $1`, userID).Scan(&email); err != nil {
		writeError(w, http.StatusUnauthorized, "unknown user")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": userID, "email": email})
}

// completeLogin finds-or-creates the user by email and issues a session.
func (a *Auth) completeLogin(w http.ResponseWriter, r *http.Request, verifiedEmail string) {
	email := normalizeEmail(verifiedEmail)
	var userID int64
	err := a.pool.QueryRow(r.Context(),
		`select id from users where email = $1`, email).Scan(&userID)
	switch {
	case err == nil:
	case errors.Is(err, pgx.ErrNoRows):
		if !a.signupOpen {
			writeError(w, http.StatusForbidden, "signups are closed")
			return
		}
		if err := a.pool.QueryRow(r.Context(),
			`insert into users (email) values ($1) returning id`, email).Scan(&userID); err != nil {
			writeError(w, http.StatusInternalServerError, "could not create user")
			return
		}
	default:
		writeError(w, http.StatusInternalServerError, "could not create user")
		return
	}
	a.issueTokens(w, r, userID, "")
}

// A login starts a family. A refresh derives the user from the previous token.
func (a *Auth) issueTokens(w http.ResponseWriter, r *http.Request, userID int64, previous string) {
	raw, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create refresh token")
		return
	}
	if previous != "" {
		userID, err = a.rotate(r.Context(), previous, hashToken(raw))
	} else {
		var family string
		family, err = randomHex(16)
		if err == nil {
			_, err = a.pool.Exec(r.Context(), insertRefresh, hashToken(raw), userID, family, time.Now().Add(refreshTokenTTL))
		}
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not store refresh token")
		return
	}
	if userID == 0 {
		writeError(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}
	access, err := mintAccessToken(a.secret, userID, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not mint token")
		return
	}
	// Sweep all subjects on login and refresh, including users who never return.
	if _, err := a.pool.Exec(r.Context(),
		`with tokens as (delete from refresh_tokens where expires_at <= now()),
		      links as (delete from magic_links where expires_at <= now())
		 delete from usage_marks where created_at < $1`, time.Now().Add(-budgetWindow)); err != nil {
		slog.WarnContext(r.Context(), "expired record cleanup failed", "err", err)
	}
	http.SetCookie(w, refreshCookie(raw, int(refreshTokenTTL.Seconds())))
	writeJSON(w, http.StatusOK, map[string]string{"access_token": access})
}
