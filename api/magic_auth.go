package main

import (
	"log/slog"
	"net/http"
	"net/mail"
	"strings"
	"time"
)

const (
	magicTokenTTL   = 15 * time.Minute
	magicRatePerMin = 5
	magicRateBurst  = 5
)

// MagicRequest emails a single-use sign-in link. Always 200 unless throttled.
func (a *Auth) MagicRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	id := strings.TrimSpace(body.Email)
	addr, err := mail.ParseAddress(id)
	if err != nil || len(id) > 254 || addr.Address != id {
		writeError(w, http.StatusBadRequest, "a valid email is required")
		return
	}
	id = normalizeEmail(addr.Address)
	// Cloud Armor limits source IPs. Group aliases only for the email budget.
	if !a.magicLimiter.check(w, canonicalizeEmail(id)) {
		return
	}

	sent := func() { writeJSON(w, http.StatusOK, map[string]string{"status": "sent"}) }
	if isDisposableEmail(id) {
		sent()
		return
	}
	var exists bool
	_ = a.pool.QueryRow(r.Context(),
		`select exists(select 1 from users where email = $1)`, id).Scan(&exists)
	if !exists && !a.signupOpen {
		sent()
		return
	}

	raw, err := randomHex(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create link")
		return
	}
	if _, err := a.pool.Exec(r.Context(),
		`insert into magic_links (token_hash, email, expires_at) values ($1, $2, $3)`,
		hashToken(raw), id, time.Now().Add(magicTokenTTL)); err != nil {
		writeError(w, http.StatusInternalServerError, "could not create link")
		return
	}
	link := a.linkBaseFor(r.Header.Get("Origin")) + "/auth/magic#token=" + raw
	if err := a.mailer.SendMagicLink(r.Context(), id, link); err != nil {
		slog.ErrorContext(r.Context(), "magic link send", "err", err)
		writeError(w, http.StatusInternalServerError, "could not send link")
		return
	}
	sent()
}

// MagicVerify claims a single-use token and starts a session for its email.
func (a *Auth) MagicVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Token == "" {
		writeError(w, http.StatusBadRequest, "token required")
		return
	}
	var email string
	err := a.pool.QueryRow(r.Context(),
		`delete from magic_links where token_hash = $1 and expires_at > now() returning email`,
		hashToken(body.Token)).Scan(&email)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or expired link")
		return
	}
	a.completeLogin(w, r, email)
}

// MagicLatest returns the last captured link; only works with the fake mailer.
func (a *Auth) MagicLatest(w http.ResponseWriter, r *http.Request) {
	fm, ok := a.mailer.(*fakeMailer)
	if !ok {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	link, ok := fm.last(normalizeEmail(r.URL.Query().Get("email")))
	if !ok {
		writeError(w, http.StatusNotFound, "no link")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"link": link})
}
