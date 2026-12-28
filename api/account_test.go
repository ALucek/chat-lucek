package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestAccount_ExportScopedToCaller(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	ta, uidA := signup(t, mux, "a@x.com")
	tb, _ := signup(t, mux, "b@x.com")
	ctx := context.Background()

	cid := createConversation(t, mux, ta)
	if _, err := testPool.Exec(ctx,
		`insert into messages (conversation_id, role, content, trace)
		 values ($1,'user','hi',null),($1,'assistant','yo','{"version":2}'::jsonb)`, cid); err != nil {
		t.Fatalf("seed messages: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`insert into token_usage (user_id, prompt_tokens, completion_tokens) values ($1,3,4)`, uidA); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	// B gets its own conversation to prove scoping.
	_ = createConversation(t, mux, tb)

	rec := do(t, mux, http.MethodGet, "/api/account/export", ta, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("want attachment disposition, got %q", cd)
	}
	if !strings.Contains(rec.Body.String(), "\n  ") {
		t.Fatalf("want indented (pretty) JSON")
	}

	var out struct {
		Profile struct {
			Email string `json:"email"`
		} `json:"profile"`
		Conversations []struct {
			Messages []struct {
				Role  string          `json:"role"`
				Trace json.RawMessage `json:"trace"`
			} `json:"messages"`
		} `json:"conversations"`
		Usage []map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Profile.Email != "a@x.com" {
		t.Fatalf("email: got %q", out.Profile.Email)
	}
	if len(out.Conversations) != 1 {
		t.Fatalf("want 1 conversation, got %d", len(out.Conversations))
	}
	if len(out.Conversations[0].Messages) != 2 {
		t.Fatalf("want 2 messages, got %d", len(out.Conversations[0].Messages))
	}
	if len(out.Usage) != 1 {
		t.Fatalf("want 1 usage row, got %d", len(out.Usage))
	}
}

func TestAccount_ExportIncludesSummary(t *testing.T) {
	resetDB(t)
	ctx := context.Background()
	mux := newTestMux(nil)
	ta, uid := signup(t, mux, "a@x.com")
	var cid int64
	testPool.QueryRow(ctx, `insert into conversations (user_id) values ($1) returning id`, uid).Scan(&cid)
	testPool.Exec(ctx, `update conversations set summary='RECAP' where id=$1`, cid)

	rec := do(t, mux, http.MethodGet, "/api/account/export", ta, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rec.Code)
	}
	var out accountExport
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Conversations) != 1 || out.Conversations[0].Summary == nil || *out.Conversations[0].Summary != "RECAP" {
		t.Fatalf("export missing summary: %+v", out.Conversations)
	}
	if out.Conversations[0].Messages == nil || out.Usage == nil {
		t.Fatal("empty messages and usage must be JSON arrays")
	}
}

func TestAccount_ExportRequiresAuth(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	rec := do(t, mux, http.MethodGet, "/api/account/export", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}

func TestAccount_DeleteCascades(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	ta, uidA := signup(t, mux, "a@x.com")
	ctx := context.Background()

	cid := createConversation(t, mux, ta)
	if _, err := testPool.Exec(ctx,
		`insert into messages (conversation_id, role, content) values ($1,'user','hi')`, cid); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`insert into token_usage (user_id, prompt_tokens, completion_tokens) values ($1,1,2)`, uidA); err != nil {
		t.Fatalf("seed usage: %v", err)
	}
	if _, err := testPool.Exec(ctx,
		`insert into refresh_tokens (token_hash, user_id, family_id, expires_at)
		 values ('h', $1, 'f', now() + interval '1 day')`, uidA); err != nil {
		t.Fatalf("seed refresh token: %v", err)
	}

	rec := do(t, mux, http.MethodDelete, "/api/account", ta,
		map[string]string{"confirm_email": "a@x.com"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("want 204, got %d", rec.Code)
	}
	if cookies := rec.Result().Cookies(); len(cookies) == 0 {
		t.Fatalf("expected a cleared refresh cookie")
	}

	for _, tbl := range []string{"users", "conversations", "messages", "token_usage", "refresh_tokens"} {
		var n int
		if err := testPool.QueryRow(ctx,
			"select count(*) from "+tbl).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tbl, err)
		}
		if n != 0 {
			t.Fatalf("%s: want 0 rows after delete, got %d", tbl, n)
		}
	}
}

func TestAccount_DeleteRequiresAuth(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	rec := do(t, mux, http.MethodDelete, "/api/account", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", rec.Code)
	}
}

func TestAccount_DeleteOnlyClearsConfirmedEmailLinks(t *testing.T) {
	resetDB(t)
	mux := newTestMux(nil)
	ta, _ := signup(t, mux, "a@x.com")
	ctx := t.Context()
	if _, err := testPool.Exec(ctx, `
		insert into magic_links (token_hash, email, expires_at) values
		  ('a', 'a@x.com', now() + interval '10 minutes'),
		  ('b', 'b@x.com', now() + interval '10 minutes')`); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		email  string
		status int
		links  string
	}{
		{"b@x.com", http.StatusBadRequest, "ab"},
		{"a@x.com", http.StatusNoContent, "b"},
	} {
		rec := do(t, mux, http.MethodDelete, "/api/account", ta,
			map[string]string{"confirm_email": tc.email})
		if rec.Code != tc.status {
			t.Fatalf("confirm %s: got %d, want %d", tc.email, rec.Code, tc.status)
		}
		var links string
		if err := testPool.QueryRow(ctx,
			`select string_agg(token_hash, '' order by token_hash) from magic_links`).Scan(&links); err != nil {
			t.Fatal(err)
		}
		if links != tc.links {
			t.Fatalf("confirm %s: remaining links %q, want %q", tc.email, links, tc.links)
		}
	}
}
