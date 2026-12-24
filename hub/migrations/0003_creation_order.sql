-- +goose Up
-- Keys and devices are listed in the order they were created. created_at has millisecond resolution, so two rows made in the same
-- millisecond tie, and the random id that used to break the tie put them in a random order. ord is a monotonic tie-breaker.
-- Additive: the previous release inserts without it (the identity fills it in) and still orders by created_at, id.

ALTER TABLE keys ADD COLUMN ord bigint GENERATED ALWAYS AS IDENTITY;
ALTER TABLE devices ADD COLUMN ord bigint GENERATED ALWAYS AS IDENTITY;

-- +goose Down
ALTER TABLE devices DROP COLUMN ord;
ALTER TABLE keys DROP COLUMN ord;
