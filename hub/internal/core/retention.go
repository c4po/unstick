package core

import "context"

// retentionLockKey is the Postgres advisory lock that lets only one hub instance delete at a time ("UNRT").
const retentionLockKey int64 = 0x554e5254

// RetentionPolicy says how long data is kept once it has stopped being useful. A field that is zero keeps that kind forever.
// Nothing that is still in use is ever touched: pending asks, live keys and devices, and the accounts themselves stay until the
// person deletes the account (which removes everything at once).
type RetentionPolicy struct {
	// AskDays: an ask that is no longer pending (answered, expired, cancelled, ...) is deleted this many days after it was resolved,
	// together with its title, body, action, answer and its audit rows.
	AskDays int
	// AuditDays: every audit row (what happened and when; it holds no request content) is deleted after this many days.
	AuditDays int
	// RevokedDays: a revoked agent key (and the address it was last used from) or a revoked device is deleted this many days after it
	// was revoked. A key that still has asks is kept until they are gone.
	RevokedDays int
	// Batch is the number of rows one statement deletes (default 1000) and MaxBatches how many statements one pass runs per kind
	// (default 100), so a big backlog is worked off over several passes and never holds locks for long.
	Batch      int
	MaxBatches int
}

// Enabled reports whether the policy deletes anything.
func (p RetentionPolicy) Enabled() bool { return p.AskDays > 0 || p.AuditDays > 0 || p.RevokedDays > 0 }

// RetentionResult counts what one pass deleted.
type RetentionResult struct {
	Asks, Audit, Keys, Devices int64
	// Busy: another instance was deleting, so this pass stopped without finishing.
	Busy bool
}

// Total is the number of rows deleted.
func (r RetentionResult) Total() int64 { return r.Asks + r.Audit + r.Keys + r.Devices }

const dayMS = 86_400_000

// Retain runs one retention pass. It deletes in small batches, each in its own transaction that first takes an advisory lock, so
// several instances (or an overlapping pass) never delete at the same time and the rest of the hub never waits behind it. It is safe
// to stop at any point: the next pass continues where this one ended. On an error the counts so far are still returned.
func (s *Store) Retain(ctx context.Context, p RetentionPolicy) (RetentionResult, error) {
	var res RetentionResult
	if p.Batch <= 0 {
		p.Batch = 1000
	}
	if p.MaxBatches <= 0 {
		p.MaxBatches = 100
	}
	cutoff := func(days int) int64 { return s.now() - int64(days)*dayMS }

	steps := []struct {
		on  bool
		n   *int64
		run func(t *txn) (int64, error)
	}{
		{p.AskDays > 0, &res.Asks, func(t *txn) (int64, error) { return s.deleteOldAsks(ctx, t, cutoff(p.AskDays), p.Batch) }},
		{p.AuditDays > 0, &res.Audit, func(t *txn) (int64, error) {
			tag, err := t.Exec(ctx, `DELETE FROM audit WHERE id IN (SELECT id FROM audit WHERE ts < $1 ORDER BY ts LIMIT $2)`, cutoff(p.AuditDays), p.Batch)
			return tag.RowsAffected(), err
		}},
		// After the asks, so a key whose asks have just gone can go in the same pass. The hidden key the test requests are sent with is
		// created already revoked and is reused every time: it is not a leftover.
		{p.RevokedDays > 0, &res.Keys, func(t *txn) (int64, error) {
			tag, err := t.Exec(ctx, `DELETE FROM keys WHERE id IN (
				SELECT k.id FROM keys k WHERE k.revoked_at < $1 AND NOT starts_with(k.hash, $2)
				  AND NOT EXISTS (SELECT 1 FROM asks a WHERE a.key_id = k.id) LIMIT $3)`, cutoff(p.RevokedDays), testSenderMarker, p.Batch)
			return tag.RowsAffected(), err
		}},
		{p.RevokedDays > 0, &res.Devices, func(t *txn) (int64, error) {
			tag, err := t.Exec(ctx, `DELETE FROM devices WHERE id IN (SELECT id FROM devices WHERE revoked_at < $1 LIMIT $2)`, cutoff(p.RevokedDays), p.Batch)
			return tag.RowsAffected(), err
		}},
	}
	for _, st := range steps {
		if !st.on {
			continue
		}
		for i := 0; i < p.MaxBatches; i++ {
			n, busy, err := s.retainBatch(ctx, st.run)
			*st.n += n
			if err != nil {
				return res, err
			}
			if busy {
				res.Busy = true
				return res, nil
			}
			if n < int64(p.Batch) {
				break
			}
		}
	}
	return res, nil
}

// retainBatch runs one deletion batch in a transaction that holds the retention lock; busy means somebody else holds it.
func (s *Store) retainBatch(ctx context.Context, run func(t *txn) (int64, error)) (n int64, busy bool, err error) {
	err = s.inTx(ctx, func(t *txn) error {
		n, busy = 0, false // inTx may run this again after a deadlock
		var got bool
		if err := t.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, retentionLockKey).Scan(&got); err != nil {
			return err
		}
		if !got {
			busy = true
			return nil
		}
		var e error
		n, e = run(t)
		return e
	})
	return n, busy, err
}

// deleteOldAsks deletes up to limit resolved asks older than cutoff and the audit rows that belong to them (the audit table has no
// foreign key to asks, so it is cleaned here).
func (s *Store) deleteOldAsks(ctx context.Context, t *txn, cutoff int64, limit int) (int64, error) {
	rows, err := t.Query(ctx, `DELETE FROM asks WHERE id IN (
		SELECT id FROM asks WHERE status <> 'pending' AND resolved_at < $1 ORDER BY resolved_at LIMIT $2 FOR UPDATE SKIP LOCKED) RETURNING id`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	var gone []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		gone = append(gone, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(gone) == 0 {
		return 0, nil
	}
	if _, err := t.Exec(ctx, `DELETE FROM audit WHERE ask_id = ANY($1)`, gone); err != nil {
		return 0, err
	}
	return int64(len(gone)), nil
}
