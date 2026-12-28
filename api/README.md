## Setup

Requires Go 1.26+ and Docker (for local Postgres). Run from the repo root:

```bash
cp .env.example .env    # fill in Google and JWT secrets
make db-up              # start Postgres
make migrate-up         # apply migrations
make api-run            # serve on :8080
```

Chat runs through the [agent](../agent/) service; start it too, and point `AGENT_URL` at it (default `http://localhost:8081`).

## Routes

Send `Authorization: Bearer <access token>` on all `/api/` requests except sign-in, refresh, and logout. The fake mailer also exposes `/api/magic/latest` for end-to-end tests.

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/livez` | Liveness probe |
| `GET` | `/readyz` | Readiness probe (checks the database) |
| `GET` | `/agentz` | api-to-agent integration check (dev host only) |
| `POST` | `/api/google` | Sign in with a Google auth code, returns tokens |
| `POST` | `/api/magic/request` | Email a single-use magic sign-in link |
| `POST` | `/api/magic/verify` | Verify a magic-link token, returns tokens |
| `GET` | `/api/magic/latest` | Read the last sign-in link (fake mailer only) |
| `POST` | `/api/refresh` | Rotate the refresh token and issue an access token |
| `POST` | `/api/logout` | End the current session and clear the refresh cookie |
| `GET` | `/api/me` | Current user |
| `GET` | `/api/conversations` | List the current user's conversations |
| `POST` | `/api/conversations` | Create a conversation |
| `GET` | `/api/conversations/{id}/messages` | Message history |
| `PATCH` | `/api/conversations/{id}` | Rename a conversation |
| `DELETE` | `/api/conversations/{id}` | Delete a conversation |
| `POST` | `/api/conversations/{id}/messages` | Send a message, stream the reply (SSE) |
| `POST` | `/api/messages/{id}/feedback` | Rate a reply, optionally with a comment |
| `DELETE` | `/api/messages/{id}/feedback` | Clear feedback on a reply |
| `GET` | `/api/account/export` | Download the current user's data as JSON |
| `DELETE` | `/api/account` | Delete the account after confirming the email |
| `GET` | `/api/usage` | Current user's run count against the daily budget |

## Schema

| Table | Columns |
| --- | --- |
| `users` | `id`, `email`, `created_at` |
| `refresh_tokens` | `token_hash`, `user_id`, `family_id`, `expires_at`, `revoked`, `created_at` |
| `magic_links` | `token_hash`, `email`, `expires_at`, `created_at` |
| `conversations` | `id`, `user_id`, `title`, `summary`, `summary_through_message_id`, `created_at`, `updated_at` |
| `messages` | `id`, `conversation_id`, `role`, `content`, `trace`, `langsmith_run_id`, `created_at` |
| `message_feedback` | `id`, `message_id`, `user_id`, `rating`, `comment`, `langsmith_feedback_id`, `created_at`, `updated_at` |
| `token_usage` | `id`, `user_id`, `prompt_tokens`, `completion_tokens`, `created_at` |
| `usage_marks` | `id`, `subject_hash`, `created_at`, `reserved_until` |

The `user_id` and `conversation_id` columns are foreign keys to their parent tables. Deletes cascade down the `users` > `conversations` > `messages` > `message_feedback` chain. Usage marks survive account deletion so signing up again keeps the same rolling budget. Login and refresh sweep marks older than 24 hours.