package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Chat holds the conversation/message handlers and their dependencies.
type Chat struct {
	pool        *pgxpool.Pool
	agent       *agentClient
	runsBudget  int
	ownerEmail  string
	usageSecret []byte
	mirror      feedbackMirror
	devHost     string // requests to this host route to the candidate agent
}

type conversation struct {
	ID        int64     `json:"id"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Agentz canned-checks the api->agent path; dev host only (404 elsewhere).
func (c *Chat) Agentz(w http.ResponseWriter, r *http.Request) {
	if c.devHost == "" || r.Host != c.devHost {
		http.NotFound(w, r)
		return
	}
	gotText := false
	usage, err := c.agent.run(r.Context(),
		[]llmMessage{{Role: "user", Content: "What is your name?"}}, "", true,
		runHandlers{onDelta: func(_, text string) {
			if text != "" {
				gotText = true
			}
		}})
	if err != nil || !gotText || usage.Completion == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "agent unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type message struct {
	ID        int64                `json:"id"`
	Role      string               `json:"role"`
	Content   string               `json:"content"`
	CreatedAt time.Time            `json:"created_at"`
	Trace     json.RawMessage      `json:"trace,omitempty"`
	Feedback  *messageFeedbackView `json:"feedback,omitempty"`
}

// messageFeedbackView is the caller's own rating on a message, for rehydration.
type messageFeedbackView struct {
	Rating int `json:"rating"`
}

// traceNode is one node in a run's event log (persisted and streamed).
type traceNode struct {
	nodeFrame
	buf    strings.Builder
	Output json.RawMessage `json:"output,omitempty"`
	Text   string          `json:"text,omitempty"`
}

// messageTrace is a run's ordered event log persisted on a reply.
type messageTrace struct {
	Version int          `json:"version"`
	Nodes   []*traceNode `json:"nodes"`
}

func (n *traceNode) isAnswer() bool {
	return n.Type == "text" && n.ParentID == nil
}

const maxMessageChars = 8000
const maxFeedbackChars = 2000

// summaryFrame prefixes a stored summary re-sent to the agent as prior context.
const summaryFrame = "Here is a summary of the earlier conversation so far:\n\n"

// List returns the caller's conversations, newest activity first.
func (c *Chat) List(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFromContext(r.Context())
	list, err := queryRows[conversation](r.Context(), c.pool,
		`select id, coalesce(title,'') as title, created_at, updated_at
		 from conversations where user_id = $1 order by updated_at desc`, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list conversations")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// Create makes a new (untitled) conversation for the caller.
func (c *Chat) Create(w http.ResponseWriter, r *http.Request) {
	userID, _ := userIDFromContext(r.Context())
	var cv conversation
	err := c.pool.QueryRow(r.Context(),
		`insert into conversations (user_id) values ($1)
		 returning id, coalesce(title,''), created_at, updated_at`, userID).
		Scan(&cv.ID, &cv.Title, &cv.CreatedAt, &cv.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create conversation")
		return
	}
	writeJSON(w, http.StatusCreated, cv)
}

// ownsConversation writes the 404/500 itself; callers return when it's false.
func (c *Chat) ownsConversation(w http.ResponseWriter, r *http.Request, id, userID int64) bool {
	var owned bool
	if err := c.pool.QueryRow(r.Context(),
		`select exists(select 1 from conversations where id = $1 and user_id = $2)`,
		id, userID).Scan(&owned); err != nil {
		writeError(w, http.StatusInternalServerError, "lookup failed")
		return false
	}
	if !owned {
		writeError(w, http.StatusNotFound, "conversation not found")
		return false
	}
	return true
}

// messageRunID returns the message's run id, or ok=false if not the caller's.
func (c *Chat) messageRunID(w http.ResponseWriter, r *http.Request, msgID, userID int64) (runID *string, ok bool) {
	err := c.pool.QueryRow(r.Context(),
		`select m.langsmith_run_id from messages m
		 join conversations conv on conv.id = m.conversation_id
		 where m.id = $1 and conv.user_id = $2`, msgID, userID).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "message not found")
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "lookup failed")
		return nil, false
	}
	return runID, true
}

// Messages returns one conversation's messages, oldest first.
func (c *Chat) Messages(w http.ResponseWriter, r *http.Request, id int64) {
	userID, _ := userIDFromContext(r.Context())

	// Ownership pre-check: "not yours" (404) vs "yours but empty" (200 []).
	if !c.ownsConversation(w, r, id, userID) {
		return
	}

	rows, err := c.pool.Query(r.Context(),
		`select m.id, m.role, m.content, m.created_at, m.trace, mf.rating
		 from messages m
		 left join message_feedback mf on mf.message_id = m.id and mf.user_id = $2
		 where m.conversation_id = $1 order by m.id`, id, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load messages")
		return
	}
	msgs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (message, error) {
		var m message
		var rating *int
		err := row.Scan(&m.ID, &m.Role, &m.Content, &m.CreatedAt, &m.Trace, &rating)
		if rating != nil {
			m.Feedback = &messageFeedbackView{Rating: *rating}
		}
		return m, err
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load messages")
		return
	}
	writeJSON(w, http.StatusOK, msgs)
}

// Rename sets a conversation's title (scoped to the caller). 204 on success.
func (c *Chat) Rename(w http.ResponseWriter, r *http.Request, id int64) {
	userID, _ := userIDFromContext(r.Context())
	var body struct {
		Title string `json:"title"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Title == "" {
		writeError(w, http.StatusBadRequest, "title required")
		return
	}
	// No updated_at bump: renaming is not new activity.
	tag, err := c.pool.Exec(r.Context(),
		`update conversations set title = $1 where id = $2 and user_id = $3`,
		body.Title, id, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update failed")
		return
	}
	if tag.RowsAffected() == 0 { // not owned or missing
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Delete removes a conversation (caller-scoped); messages cascade. 204.
func (c *Chat) Delete(w http.ResponseWriter, r *http.Request, id int64) {
	userID, _ := userIDFromContext(r.Context())
	tag, err := c.pool.Exec(r.Context(),
		`delete from conversations where id = $1 and user_id = $2`, id, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Send streams the assistant's reply to a new user message over SSE.
func (c *Chat) Send(w http.ResponseWriter, r *http.Request, id int64) {
	userID, _ := userIDFromContext(r.Context())

	// Scope the conversation and load its context before accepting the turn.
	var email string
	var summary *string
	var watermark *int64
	err := c.pool.QueryRow(r.Context(),
		`select u.email, c.summary, c.summary_through_message_id
		 from conversations c join users u on u.id = c.user_id
		 where c.id = $1 and c.user_id = $2`, id, userID).Scan(&email, &summary, &watermark)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "lookup failed")
		return
	}

	var body struct {
		Content string `json:"content"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Content == "" {
		writeError(w, http.StatusBadRequest, "content required")
		return
	}
	if utf8.RuneCountInString(body.Content) > maxMessageChars {
		writeError(w, http.StatusBadRequest, "message too long (max 8000 characters)")
		return
	}

	subject := subjectHash(c.usageSecret, canonicalizeEmail(email))
	owner := c.ownerEmail != "" && email == c.ownerEmail
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	mark, err := c.reserveRun(ctx, subject, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "usage check failed")
		return
	}
	if mark == 0 {
		writeError(w, http.StatusTooManyRequests, "daily run limit exceeded")
		return
	}
	defer func() {
		if mark != 0 {
			c.releaseRun(mark)
		}
	}()

	// Persist the user message first, so it survives a failed model call.
	if _, err := c.pool.Exec(ctx,
		`insert into messages (conversation_id, role, content) values ($1, 'user', $2)`,
		id, body.Content); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save message")
		return
	}

	msgs, err := queryRows[llmMessage](ctx, c.pool,
		`select m.id::text as id, role, content from messages m
		 where conversation_id = $1 and m.id > coalesce($2::bigint, 0) order by m.id`, id, watermark)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load history")
		return
	}

	// Prepend the stored summary as the opening turn for prior context.
	if summary != nil && watermark != nil {
		msgs = append([]llmMessage{{Role: "user", Content: summaryFrame + *summary}}, msgs...)
	}

	firstMessage := watermark == nil && len(msgs) == 1 // just the inserted user message

	// Commit to the stream: from here, failures are reported as SSE events.
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	emit := func(event string, data any) {
		payload, _ := json.Marshal(data)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, payload)
		flusher.Flush()
	}

	var reply strings.Builder
	var runID string
	var summaryText *string
	var summaryThroughID *int64
	var nodes []*traceNode
	byID := map[string]*traceNode{}
	dev := c.devHost != "" && r.Host == c.devHost
	usage, err := c.agent.run(ctx, msgs, strconv.FormatInt(id, 10), dev, runHandlers{
		onNode: func(f nodeFrame) {
			n := &traceNode{nodeFrame: f}
			nodes = append(nodes, n)
			byID[f.ID] = n
			emit("node", f)
		},
		onDelta: func(id, text string) {
			if n := byID[id]; n != nil {
				n.buf.WriteString(text)
				if n.isAnswer() {
					reply.WriteString(text)
				}
			}
			emit("delta", map[string]string{"id": id, "text": text})
		},
		onNodeEnd: func(id string, output json.RawMessage) {
			if n := byID[id]; n != nil {
				n.Output = output
				if n.Type == "compaction" {
					var o struct {
						SummaryThroughID *int64 `json:"summary_through_id,string"`
					}
					if json.Unmarshal(output, &o) == nil && o.SummaryThroughID != nil {
						summaryText = new(n.buf.String())
						summaryThroughID = o.SummaryThroughID
					}
				}
			}
			emit("node_end", map[string]any{"id": id, "output": output})
		},
		onMeta: func(rid string) { runID = rid },
	})
	if err != nil {
		slog.ErrorContext(ctx, "stream", "err", err)
		emit("error", map[string]string{"error": "stream failed"})
		return
	}

	// Persist the complete reply and bump activity time.
	var savedTrace *messageTrace
	for _, n := range nodes {
		n.Text = n.buf.String()
		if !n.isAnswer() && savedTrace == nil {
			savedTrace = &messageTrace{Version: 2, Nodes: nodes}
		}
	}

	// Save the reply and charge the reserved slot together.
	var batch pgx.Batch
	var msgID int64
	batch.Queue(`insert into messages (conversation_id, role, content, trace, langsmith_run_id)
		values ($1, 'assistant', $2, $3, nullif($4, '')) returning id`,
		id, reply.String(), savedTrace, runID).QueryRow(func(row pgx.Row) error {
		return row.Scan(&msgID)
	})

	var title *string
	if firstMessage {
		title = new(firstWords(body.Content, 5))
	}
	batch.Queue(`update conversations set updated_at = now(), title = coalesce(title, $2),
		summary = coalesce($3, summary),
		summary_through_message_id = coalesce($4, summary_through_message_id)
		where id = $1 returning title`, id, title, summaryText, summaryThroughID).
		QueryRow(func(row pgx.Row) error { return row.Scan(&title) })
	batch.Queue(`insert into token_usage (user_id, prompt_tokens, completion_tokens) values ($1, $2, $3)`,
		userID, usage.Prompt, usage.Completion)
	err = pgx.BeginFunc(ctx, c.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `update usage_marks set created_at = now(), reserved_until = null
			where id = $1 and reserved_until > now()`, mark)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("run reservation expired")
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
	if err != nil {
		slog.ErrorContext(ctx, "save reply", "err", err)
		emit("error", map[string]string{"error": "could not save reply"})
		return
	}
	mark = 0
	emit("done", map[string]int64{"message_id": msgID})
	if firstMessage {
		emit("title", map[string]string{"title": *title})
	}
}

// Feedback upserts the caller's rating and note, then mirrors to LangSmith.
func (c *Chat) Feedback(w http.ResponseWriter, r *http.Request, msgID int64) {
	userID, _ := userIDFromContext(r.Context())
	var body struct {
		Rating  int    `json:"rating"`
		Comment string `json:"comment"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Rating != -1 && body.Rating != 1 {
		writeError(w, http.StatusBadRequest, "rating must be -1 or 1")
		return
	}
	if utf8.RuneCountInString(body.Comment) > maxFeedbackChars {
		writeError(w, http.StatusBadRequest, "comment too long (max 2000 characters)")
		return
	}

	// Ownership: the message must belong to one of the caller's conversations.
	runID, ok := c.messageRunID(w, r, msgID, userID)
	if !ok {
		return
	}

	feedbackID := uuid.NewString()
	var comment any
	if body.Comment != "" {
		comment = body.Comment
	}
	var savedFeedbackID string
	if err := c.pool.QueryRow(r.Context(),
		`insert into message_feedback (message_id, user_id, rating, comment, langsmith_feedback_id)
		 values ($1, $2, $3, $4, $5)
		 on conflict (message_id, user_id)
		 do update set rating = excluded.rating, comment = excluded.comment, updated_at = now()
		 returning langsmith_feedback_id`,
		msgID, userID, body.Rating, comment, feedbackID).Scan(&savedFeedbackID); err != nil {
		writeError(w, http.StatusInternalServerError, "feedback failed")
		return
	}

	if runID != nil && *runID != "" && c.mirror != nil && c.mirror.enabled() {
		score := 0.0
		if body.Rating == 1 {
			score = 1.0
		}
		c.mirror.upsertScore(savedFeedbackID, *runID, score)
		// The note rides its own key, with a stable id derived from the score's.
		commentID := commentFeedbackID(savedFeedbackID)
		if body.Comment != "" {
			c.mirror.upsertComment(commentID, *runID, body.Comment)
		} else {
			c.mirror.deleteFeedback(commentID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ClearFeedback removes the caller's rating and note, and scrubs LangSmith.
func (c *Chat) ClearFeedback(w http.ResponseWriter, r *http.Request, msgID int64) {
	userID, _ := userIDFromContext(r.Context())

	// Ownership: the message must belong to one of the caller's conversations.
	if _, ok := c.messageRunID(w, r, msgID, userID); !ok {
		return
	}

	var savedFeedbackID string
	err := c.pool.QueryRow(r.Context(),
		`delete from message_feedback where message_id = $1 and user_id = $2
		 returning langsmith_feedback_id`, msgID, userID).Scan(&savedFeedbackID)
	if errors.Is(err, pgx.ErrNoRows) {
		w.WriteHeader(http.StatusNoContent) // nothing to clear; idempotent
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "clear failed")
		return
	}

	if c.mirror != nil && c.mirror.enabled() {
		c.mirror.deleteFeedback(savedFeedbackID)
		c.mirror.deleteFeedback(commentFeedbackID(savedFeedbackID))
	}
	w.WriteHeader(http.StatusNoContent)
}

// firstWords returns the first n whitespace-separated words of s.
func firstWords(s string, n int) string {
	words := strings.Fields(s)
	if len(words) > n {
		words = words[:n]
	}
	return strings.Join(words, " ")
}
