-- +goose Up
-- Who is long-polling which ask, across ALL hub instances. One row per waited-on ask, so "at most one waiter per ask" and
-- "at most N waiters per account" are exact however the load balancer spreads the requests.
--
-- A row says "this waiter holds a connection on that instance until expires_at". expires_at is the longest wait plus a margin, so a
-- row left behind by a crashed instance stops counting by itself; nothing has to clean it up for correctness.
-- Additive only: the previous release of the hub does not know this table and keeps working next to the new one.

CREATE TABLE ask_waiters (
    ask_id      text PRIMARY KEY REFERENCES asks(id) ON DELETE CASCADE,
    user_id     text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    waiter_id   text NOT NULL,            -- chosen by the client: the same id reconnecting takes the ask over
    reg_id      text NOT NULL,            -- one per registration, so a late Close of a replaced waiter removes nothing of the new one
    instance_id text NOT NULL,            -- the hub instance holding the connection
    expires_at  bigint NOT NULL
);
CREATE INDEX ask_waiters_user ON ask_waiters(user_id, expires_at);
CREATE INDEX ask_waiters_instance ON ask_waiters(instance_id);

-- +goose Down
DROP TABLE ask_waiters;
