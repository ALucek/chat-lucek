package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestSend_ConversationTitle(t *testing.T) {
	for _, tc := range []struct{ name, initial, want string }{
		{"generated", "", "Plan a trip to Japan"},
		{"renamed", "Vacation", "Vacation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resetDB(t)
			mux := newTestMux(fakeAgent(t, http.StatusOK, textFrames("a", "ok"), endFrame))
			token, _ := signup(t, mux, "a@x.com")
			cid := createConversation(t, mux, token)
			path := fmt.Sprintf("/api/conversations/%d", cid)
			if tc.initial != "" {
				do(t, mux, http.MethodPatch, path, token, map[string]string{"title": tc.initial})
			}

			first := do(t, mux, http.MethodPost, path+"/messages", token,
				map[string]string{"content": "Plan a trip to Japan next year please"})
			done, title, ok := strings.Cut(first.Body.String(), "event: title")
			if !ok || !strings.Contains(done, "event: done") || !strings.Contains(title, fmt.Sprintf(`"title":%q`, tc.want)) {
				t.Fatalf("expected done then title %q, got %s", tc.want, first.Body)
			}

			second := do(t, mux, http.MethodPost, path+"/messages", token,
				map[string]string{"content": "another message entirely"})
			if !strings.Contains(second.Body.String(), "event: done") || strings.Contains(second.Body.String(), "event: title") {
				t.Fatalf("expected done without a new title, got %s", second.Body)
			}
			var stored string
			err := testPool.QueryRow(t.Context(), `select title from conversations where id=$1`, cid).Scan(&stored)
			if err != nil || stored != tc.want {
				t.Fatalf("stored title=%q, want %q (err=%v)", stored, tc.want, err)
			}
		})
	}
}
