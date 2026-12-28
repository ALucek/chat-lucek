-- +goose Up
create index refresh_tokens_expires_at_idx on refresh_tokens (expires_at);

-- Deleting a chat checks this reference once per deleted message.
create index conversations_summary_through_message_id_idx
  on conversations (summary_through_message_id)
  where summary_through_message_id is not null;

-- +goose Down
drop index conversations_summary_through_message_id_idx;
drop index refresh_tokens_expires_at_idx;
