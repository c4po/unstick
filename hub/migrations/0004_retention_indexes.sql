-- +goose Up
-- The retention job (internal/core/retention.go) looks for old rows by time. Without these indexes every pass would read whole tables.
-- Additive only: the previous release does not know them and keeps working next to the new one.

CREATE INDEX asks_resolved ON asks(resolved_at) WHERE resolved_at IS NOT NULL;
CREATE INDEX audit_ts ON audit(ts);
CREATE INDEX keys_revoked ON keys(revoked_at) WHERE revoked_at IS NOT NULL;
CREATE INDEX devices_revoked ON devices(revoked_at) WHERE revoked_at IS NOT NULL;

-- +goose Down
DROP INDEX devices_revoked;
DROP INDEX keys_revoked;
DROP INDEX audit_ts;
DROP INDEX asks_resolved;
