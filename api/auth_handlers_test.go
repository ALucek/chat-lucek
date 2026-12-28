package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// googleLogin signs in via POST /api/google; returns the refresh cookie.
func googleLogin(t *testing.T, mux http.Handler, email string) string {
	t.Helper()
	return refreshCookieOf(t, do(t, mux, http.MethodPost, "/api/google", "",
		map[string]string{"code": "e2e:" + email}))
}

// refreshCookieOf returns the refresh_token value from a response's Set-Cookie.
func refreshCookieOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == refreshCookieName {
			return c.Value
		}
	}
	t.Fatal("no refresh_token cookie in response")
	return ""
}

// doCookie sends method+path carrying a refresh_token cookie.
func doCookie(t *testing.T, mux http.Handler, method, path, refreshToken string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if refreshToken != "" {
		req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: refreshToken})
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestMe_ReturnsUser(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	token, uid := signup(t, mux, "me@x.com")
	rec := do(t, mux, http.MethodGet, "/api/me", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	var out struct {
		ID    int64  `json:"id"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.ID != uid || out.Email != "me@x.com" {
		t.Fatalf("unexpected user: %+v", out)
	}
}

func TestMe_NoToken(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	rec := do(t, mux, http.MethodGet, "/api/me", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}

func TestRefresh_IssuedAsHttpOnlyCookie(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	rec := do(t, mux, http.MethodPost, "/api/google", "",
		map[string]string{"code": "e2e:cookie@x.com"})

	var c *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == refreshCookieName {
			c = ck
		}
	}
	if c == nil {
		t.Fatal("no refresh_token cookie on login")
	}
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/api" {
		t.Fatalf("wrong cookie attrs: %+v", c)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("refresh_token")) {
		t.Fatal("login response body leaked the refresh token")
	}
}

func TestRefresh_Then_LogoutRevokes(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	r0 := googleLogin(t, mux, "r@x.com")

	rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0)
	r1 := refreshCookieOf(t, rr)
	// A logout sent with the previous cookie must also invalidate its successor.
	if lo := doCookie(t, mux, http.MethodPost, "/api/logout", r0); lo.Code != http.StatusNoContent {
		t.Fatalf("logout: want 204, got %d", lo.Code)
	}
	if rr2 := doCookie(t, mux, http.MethodPost, "/api/refresh", r1); rr2.Code != http.StatusUnauthorized {
		t.Fatalf("refresh after logout: want 401, got %d", rr2.Code)
	}
}

func TestGoogle_StoresFamilyID(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	googleLogin(t, mux, "fam@x.com")
	var family string
	if err := testPool.QueryRow(context.Background(),
		`select family_id from refresh_tokens limit 1`).Scan(&family); err != nil {
		t.Fatalf("query family_id: %v", err)
	}
	if family == "" {
		t.Fatal("family_id must be set on a new refresh token")
	}
}

func TestRefresh_RotatesToken(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	r0 := googleLogin(t, mux, "rot@x.com")

	rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0)
	if rr.Code != http.StatusOK {
		t.Fatalf("refresh: want 200, got %d", rr.Code)
	}
	r1 := refreshCookieOf(t, rr)
	if r1 == "" || r1 == r0 {
		t.Fatalf("refresh must rotate the token, got %q (old %q)", r1, r0)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r1); rr.Code != http.StatusOK {
		t.Fatalf("new token: want 200, got %d", rr.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0); rr.Code != http.StatusUnauthorized {
		t.Fatalf("old token reuse: want 401, got %d", rr.Code)
	}
}

func TestRefresh_ReuseRevokesFamilyOnly(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	// Two sign-ins of the same user → two refresh-token families.
	r0 := googleLogin(t, mux, "reuse@x.com")
	rB := googleLogin(t, mux, "reuse@x.com")

	r1 := refreshCookieOf(t, doCookie(t, mux, http.MethodPost, "/api/refresh", r0))
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0); rr.Code != http.StatusUnauthorized {
		t.Fatalf("replay: want 401, got %d", rr.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r1); rr.Code != http.StatusUnauthorized {
		t.Fatalf("family sibling after reuse: want 401, got %d", rr.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", rB); rr.Code != http.StatusOK {
		t.Fatalf("other family after reuse: want 200, got %d", rr.Code)
	}
}

func TestRefresh_PurgesExpiredRecords(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	r0 := googleLogin(t, mux, "purge@x.com")
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `
		insert into refresh_tokens (token_hash, user_id, family_id, expires_at)
		  select 'stale', id, 'old', now() - interval '1 hour' from users;
		insert into magic_links (token_hash, email, expires_at) values
		  ('old', 'other@x.com', now() - interval '1 hour'),
		  ('live', 'other@x.com', now() + interval '10 minutes');
		insert into usage_marks (subject_hash, created_at) values
		  ('inactive', now() - interval '25 hours'), ('inactive', now() - interval '23 hours')`); err != nil {
		t.Fatal(err)
	}

	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0); rr.Code != http.StatusOK {
		t.Fatalf("refresh: want 200, got %d", rr.Code)
	}

	var ok bool
	if err := testPool.QueryRow(ctx, `
		select not exists(select 1 from refresh_tokens where token_hash = 'stale')
		   and (select token_hash from magic_links) = 'live'
		   and (select created_at from usage_marks) > now() - interval '24 hours'`).Scan(&ok); err != nil || !ok {
		t.Fatalf("expected only unexpired records after refresh: %v", err)
	}
}

func TestLogout_DeletesWithoutRevokingOthers(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	r0 := googleLogin(t, mux, "lo@x.com")
	rB := googleLogin(t, mux, "lo@x.com")

	if lo := doCookie(t, mux, http.MethodPost, "/api/logout", r0); lo.Code != http.StatusNoContent {
		t.Fatalf("logout: want 204, got %d", lo.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", r0); rr.Code != http.StatusUnauthorized {
		t.Fatalf("refresh after logout: want 401, got %d", rr.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", rB); rr.Code != http.StatusOK {
		t.Fatalf("other session after logout: want 200, got %d", rr.Code)
	}
}

func TestCompleteLogin_CreatesThenReusesUser(t *testing.T) {
	resetDB(t)
	a := &Auth{pool: testPool, secret: testSecret, signupOpen: true}
	rec := httptest.NewRecorder()
	a.completeLogin(rec, httptest.NewRequest(http.MethodPost, "/", nil), "New.User@gmail.com")
	if rec.Code != http.StatusOK {
		t.Fatalf("first login want 200, got %d (%s)", rec.Code, rec.Body)
	}
	a.completeLogin(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodPost, "/", nil), "new.user@gmail.com")
	var n int
	testPool.QueryRow(context.Background(), `select count(*) from users`).Scan(&n)
	if n != 1 {
		t.Fatalf("want 1 user after repeat login, got %d", n)
	}
}

func TestCompleteLogin_ClosedSignupRejectsNewUser(t *testing.T) {
	resetDB(t)
	a := &Auth{pool: testPool, secret: testSecret, signupOpen: false}
	rec := httptest.NewRecorder()
	a.completeLogin(rec, httptest.NewRequest(http.MethodPost, "/", nil), "stranger@gmail.com")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %d (%s)", rec.Code, rec.Body)
	}
}

func TestRefresh_RollsBackFailedReplacement(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	old := googleLogin(t, mux, "rollback@example.com")
	// Reuse the primary key to force the replacement insert to fail.
	if _, err := (&Auth{pool: testPool}).rotate(t.Context(), hashToken(old), hashToken(old)); err == nil {
		t.Fatal("expected duplicate token to fail")
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", old); rr.Code != http.StatusOK {
		t.Fatalf("old token lost after rollback: %d", rr.Code)
	}
}

func TestRefresh_ConcurrentReuseEndsFamily(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	old := googleLogin(t, mux, "parallel@example.com")
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { results <- doCookie(t, mux, http.MethodPost, "/api/refresh", old) }()
	}
	first, second := <-results, <-results
	if first.Code != http.StatusOK {
		first, second = second, first
	}
	if first.Code != http.StatusOK || second.Code != http.StatusUnauthorized {
		t.Fatalf("want one rotation and one replay, got %d and %d", first.Code, second.Code)
	}
	if rr := doCookie(t, mux, http.MethodPost, "/api/refresh", refreshCookieOf(t, first)); rr.Code != http.StatusUnauthorized {
		t.Fatalf("successor survived replay: %d", rr.Code)
	}
}
