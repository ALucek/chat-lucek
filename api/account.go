package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	exportRatePerMin = 6
	exportRateBurst  = 6
)

// Account holds the self-serve account data handlers.
type Account struct {
	pool *pgxpool.Pool
}

type exportProfile struct {
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

type exportMessage struct {
	Role      string          `json:"role"`
	Content   string          `json:"content"`
	CreatedAt time.Time       `json:"created_at"`
	Trace     json.RawMessage `json:"trace,omitempty"`
}

type exportConversation struct {
	ID        int64           `json:"id"`
	Title     string          `json:"title"`
	Summary   *string         `json:"summary,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Messages  []exportMessage `json:"messages" db:"-"`
}

type exportUsage struct {
	PromptTokens     int       `json:"prompt_tokens"`
	CompletionTokens int       `json:"completion_tokens"`
	CreatedAt        time.Time `json:"created_at"`
}

type accountExport struct {
	ExportedAt    time.Time            `json:"exported_at"`
	Profile       exportProfile        `json:"profile"`
	Conversations []exportConversation `json:"conversations"`
	Usage         []exportUsage        `json:"usage"`
}

// Export writes the caller's full stored data as a JSON attachment.
func (a *Account) Export(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFromContext(r.Context())
	ctx := r.Context()

	out := accountExport{ExportedAt: time.Now().UTC()}

	if err := a.pool.QueryRow(ctx,
		`select email, created_at from users where id = $1`, userID).
		Scan(&out.Profile.Email, &out.Profile.CreatedAt); err != nil {
		writeError(w, http.StatusInternalServerError, "could not load profile")
		return
	}

	var err error
	out.Conversations, err = queryRows[exportConversation](ctx, a.pool,
		`select id, coalesce(title,'') as title, summary, created_at, updated_at
		 from conversations where user_id = $1 order by id`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load conversations")
		return
	}

	byID := make(map[int64]*exportConversation, len(out.Conversations))
	for i := range out.Conversations {
		c := &out.Conversations[i]
		c.Messages = []exportMessage{}
		byID[c.ID] = c
	}

	msgRows, err := a.pool.Query(ctx,
		`select m.conversation_id, m.role, m.content, m.created_at, m.trace
		 from messages m join conversations c on c.id = m.conversation_id
		 where c.user_id = $1 order by m.conversation_id, m.id`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load messages")
		return
	}
	var cid int64
	var m exportMessage
	_, err = pgx.ForEachRow(msgRows, []any{&cid, &m.Role, &m.Content, &m.CreatedAt, &m.Trace}, func() error {
		if c := byID[cid]; c != nil {
			c.Messages = append(c.Messages, m)
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load messages")
		return
	}

	out.Usage, err = queryRows[exportUsage](ctx, a.pool,
		`select prompt_tokens, completion_tokens, created_at
		 from token_usage where user_id = $1 order by id`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load usage")
		return
	}

	filename := fmt.Sprintf("chat-lucek-export-%s.json", time.Now().UTC().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ") // pretty-print so the download is readable
	if err := enc.Encode(out); err != nil {
		slog.ErrorContext(ctx, "export encode", "err", err)
	}
}

// Delete removes the account after the caller re-types their email.
func (a *Account) Delete(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFromContext(r.Context())

	var body struct {
		ConfirmEmail string `json:"confirm_email"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}

	// Match on id AND email so the confirmation is enforced server-side.
	var deleted bool
	err := a.pool.QueryRow(r.Context(),
		`with removed as (
		   delete from users where id = $1 and email = $2 returning email
		 ), links as (
		   delete from magic_links using removed where magic_links.email = removed.email
		 )
		 select exists(select 1 from removed)`,
		userID, normalizeEmail(body.ConfirmEmail)).Scan(&deleted)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete account")
		return
	}
	if !deleted {
		writeError(w, http.StatusBadRequest, "email confirmation does not match")
		return
	}
	http.SetCookie(w, refreshCookie("", -1)) // clear the refresh cookie
	w.WriteHeader(http.StatusNoContent)
}
