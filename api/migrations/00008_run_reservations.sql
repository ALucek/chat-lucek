-- +goose Up
-- Existing marks are completed runs.
alter table usage_marks add column reserved_until timestamptz;

-- +goose Down
delete from usage_marks where reserved_until is not null;
alter table usage_marks drop column reserved_until;
