package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"google.golang.org/api/idtoken"
)

const serverIdleTimeout = 120 * time.Second

// WriteTimeout is left unset on purpose cuz streaming SSE response.
func newServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       serverIdleTimeout,
	}
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "migrate" {
		if err := runMigrations(migrateDSN()); err != nil {
			slog.Error("migrate", "err", err)
			os.Exit(1)
		}
		slog.Info("migrations applied")
		return
	}

	cfg, err := LoadConfig()
	if err != nil {
		slog.Error("config", "err", err)
		os.Exit(1)
	}
	setupLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := NewPool(ctx, cfg)
	if err != nil {
		slog.Error("db", "err", err)
		os.Exit(1)
	}
	defer pool.Close()

	check := func(ctx context.Context) error { return Healthy(ctx, pool) }

	auth := &Auth{pool: pool, secret: []byte(cfg.JWTSecret), verify: selectGoogleVerifier(cfg), exchange: selectGoogleExchanger(cfg), signupOpen: cfg.SignupOpen, mailer: selectMailer(cfg), linkBase: cfg.AllowedOrigin, allowedOrigins: cfg.AllowedOrigins}
	candURL := cfg.AgentCandURL
	if candURL == "" {
		candURL = candURLFor(cfg.AgentURL)
	}
	agent := &agentClient{baseURL: cfg.AgentURL, candURL: candURL, http: newAgentHTTPClient()}
	if strings.HasPrefix(cfg.AgentURL, "https") {
		ts, err := idtoken.NewTokenSource(ctx, cfg.AgentURL)
		if err != nil {
			slog.Error("agent id token", "err", err)
			os.Exit(1)
		}
		agent.token = func(context.Context) (string, error) {
			t, err := ts.Token()
			if err != nil {
				return "", err
			}
			return t.AccessToken, nil
		}
	}
	chat := &Chat{pool: pool, agent: agent, runsBudget: cfg.RunsBudgetDaily, ownerEmail: normalizeEmail(cfg.OwnerEmail), usageSecret: []byte(cfg.UsageHashSecret), mirror: newLangsmithClient(cfg.LangsmithEndpoint, cfg.LangsmithAPIKey), devHost: cfg.DevHost}
	account := &Account{pool: pool}

	mux := newMux(check, auth, chat, account)

	handler := withRequestID(withLogging(withRecover(withSecurityHeaders(withCORS(cfg.AllowedOrigins, withOriginCheck(cfg.AllowedOrigins, withMaxBody(withMaintenance(cfg.Maintenance, mux))))))))
	server := newServer(":"+cfg.Port, handler)

	go func() {
		slog.Info("listening", "port", cfg.Port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		slog.Error("shutdown", "err", err)
	}
}

// readyHandler reports 200 when the dependency check passes, 503 when it fails.
func readyHandler(check func(context.Context) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := check(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

// liveHandler reports 200 while the process serves; no dependency checks.
func liveHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

const maxBodyBytes = 1 << 20 // 1 MiB

// withMaxBody caps the request body so a single request can't exhaust memory.
func withMaxBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		next.ServeHTTP(w, r)
	})
}

// withSecurityHeaders sets baseline security headers on every response.
func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

// decodeJSON reads the (size-capped) request body into dst.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request too large")
		} else {
			writeError(w, http.StatusBadRequest, "invalid body")
		}
		return false
	}
	return true
}

// withID parses the route's {id} before the handler reads the body.
func withID(resource string, next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid "+resource+" id")
			return
		}
		next(w, r, id)
	}
}

// newMux registers every route.
func newMux(check func(context.Context) error, auth *Auth, chat *Chat, account *Account) *http.ServeMux {
	protect := func(h http.HandlerFunc) http.Handler { return auth.Middleware(h) }
	userKey := func(r *http.Request) string {
		uid, _ := userIDFromContext(r.Context())
		return strconv.FormatInt(uid, 10)
	}
	limitUser := newLimiter(chatRatePerMin, chatRateBurst).middleware(userKey)
	limitExport := newLimiter(exportRatePerMin, exportRateBurst).middleware(userKey)
	auth.magicLimiter = newLimiter(magicRatePerMin, magicRateBurst)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /livez", liveHandler())
	mux.HandleFunc("GET /readyz", readyHandler(check))
	mux.HandleFunc("GET /agentz", chat.Agentz)
	mux.HandleFunc("POST /api/google", auth.Google)
	mux.HandleFunc("POST /api/magic/request", auth.MagicRequest)
	mux.HandleFunc("POST /api/magic/verify", auth.MagicVerify)
	mux.HandleFunc("GET /api/magic/latest", auth.MagicLatest)
	mux.HandleFunc("POST /api/refresh", auth.Refresh)
	mux.HandleFunc("POST /api/logout", auth.Logout)
	mux.Handle("GET /api/me", protect(auth.Me))
	mux.Handle("GET /api/conversations", protect(chat.List))
	mux.Handle("POST /api/conversations", protect(chat.Create))
	mux.Handle("GET /api/conversations/{id}/messages", protect(withID("conversation", chat.Messages)))
	mux.Handle("PATCH /api/conversations/{id}", protect(withID("conversation", chat.Rename)))
	mux.Handle("DELETE /api/conversations/{id}", protect(withID("conversation", chat.Delete)))
	mux.Handle("GET /api/usage", protect(chat.Usage))
	mux.Handle("GET /api/account/export",
		auth.Middleware(limitExport(http.HandlerFunc(account.Export))))
	mux.Handle("DELETE /api/account", protect(account.Delete))
	mux.Handle("POST /api/messages/{id}/feedback", protect(withID("message", chat.Feedback)))
	mux.Handle("DELETE /api/messages/{id}/feedback", protect(withID("message", chat.ClearFeedback)))
	// auth first (puts user in context) → then the user-keyed limiter → handler.
	mux.Handle("POST /api/conversations/{id}/messages",
		auth.Middleware(limitUser(withID("conversation", chat.Send))))
	return mux
}
