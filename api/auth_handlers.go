package main

import (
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
	h := hashToken(c.Value)

	// Claim: authorize and consume the token
	var userID int64
	var familyID string
	err = a.pool.QueryRow(r.Context(),
		`update refresh_tokens set revoked = true
		 where token_hash = $1 and not revoked and expires_at > now()
		 returning user_id, family_id`, h).Scan(&userID, &familyID)
	if err != nil {
		// Not claimable. treat as theft and revoke its whole family.
		var reusedFamily string
		if a.pool.QueryRow(r.Context(),
			`select family_id from refresh_tokens where token_hash = $1 and revoked`, h).
			Scan(&reusedFamily) == nil {
			_, _ = a.pool.Exec(r.Context(),
				`update refresh_tokens set revoked = true where family_id = $1`, reusedFamily)
		}
		writeError(w, http.StatusUnauthorized, "invalid refresh token")
		return
	}

	// Rotate: issue a fresh access + refresh token in the same family.
	a.issueTokens(w, r, userID, familyID, http.StatusOK)
}

func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(refreshCookieName); err == nil && c.Value != "" {
		_, _ = a.pool.Exec(r.Context(),
			`delete from refresh_tokens where token_hash = $1`, hashToken(c.Value))
	}
	http.SetCookie(w, refreshCookie("", -1)) // clear it
	w.WriteHeader(http.StatusNoContent)      // idempotent: always 204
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
	family, err := randomHex(16)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start session")
		return
	}
	a.issueTokens(w, r, userID, family, http.StatusOK)
}

// issueTokens mints an access token + a hashed refresh token, writes both.
func (a *Auth) issueTokens(w http.ResponseWriter, r *http.Request, userID int64, familyID string, status int) {
	access, err := mintAccessToken(a.secret, userID, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not mint token")
		return
	}
	raw, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create refresh token")
		return
	}
	_, err = a.pool.Exec(r.Context(),
		`insert into refresh_tokens (token_hash, user_id, family_id, expires_at) values ($1, $2, $3, $4)`,
		hashToken(raw), userID, familyID, time.Now().Add(refreshTokenTTL))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not store refresh token")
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
	writeJSON(w, status, map[string]string{"access_token": access})
}
