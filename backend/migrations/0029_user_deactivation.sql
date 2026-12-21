-- +goose Up

-- A user row cannot be deleted: audit_log.user_id points at it, and the audit
-- log is append-only (see 0018), so the link can be neither removed nor
-- nulled. Taking someone's access away is therefore a flag on the row.
ALTER TABLE users ADD COLUMN deactivated_at TIMESTAMPTZ;

-- +goose Down

ALTER TABLE users DROP COLUMN deactivated_at;
