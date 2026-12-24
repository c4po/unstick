package core

import (
	"context"
	"errors"

	"github.com/c4po/unstick/hub/internal/model"
	"github.com/jackc/pgx/v5"
)

const askCols = `asks.id, asks.user_id, asks.key_id, asks.type, asks.source, asks.status, asks.status_reason, asks.version, asks.seq,
 asks.title, asks.body, asks.risk, asks.action, asks.options, asks.spec, asks.allow_comment, asks.thread, asks.replaces, asks.idem_key,
 asks.payload_hash, asks.corr, asks.challenge, asks.binding_code, asks.nonce, asks.meta, asks.flags, asks.mode, asks.require_delivery,
 asks.ttl_sec, asks.max_total_sec, asks.push_after_sec, asks.created_at, asks.expires_at, asks.push_at, asks.pushed_at, asks.reminded_at,
 asks.delivered_at, asks.seen_at, asks.lease_until, asks.acked_at, asks.resolved_at, asks.answer, asks.late_answers`

// askJoinKey selects an ask together with the name of the key that sent it (device views show the name).
const askJoinKey = `SELECT ` + askCols + `, keys.name FROM asks JOIN keys ON keys.id = asks.key_id`

func scanAsk(r rowScanner, withKey bool) (*model.Ask, error) {
	var a model.Ask
	dest := []any{&a.ID, &a.UserID, &a.KeyID, &a.Type, &a.Source, &a.Status, &a.StatusReason, &a.Version, &a.Seq,
		&a.Title, &a.Body, &a.Risk, &a.Action, &a.Options, &a.Spec, &a.AllowComment, &a.Thread, &a.Replaces, &a.IdemKey,
		&a.PayloadHash, &a.Corr, &a.Challenge, &a.BindingCode, &a.Nonce, &a.Meta, &a.Flags, &a.Mode, &a.RequireDelivery,
		&a.TTLSec, &a.MaxTotalSec, &a.PushAfterSec, &a.CreatedAt, &a.ExpiresAt, &a.PushAt, &a.PushedAt, &a.RemindedAt,
		&a.DeliveredAt, &a.SeenAt, &a.LeaseUntil, &a.AckedAt, &a.ResolvedAt, &a.Answer, &a.LateAnswers}
	if withKey {
		dest = append(dest, &a.KeyName)
	}
	if err := r.Scan(dest...); err != nil {
		return nil, err
	}
	return &a, nil
}

// one returns the single ask a query selects, or nil when there is none.
func oneAsk(ctx context.Context, q Querier, withKey bool, sql string, args ...any) (*model.Ask, error) {
	a, err := scanAsk(q.QueryRow(ctx, sql, args...), withKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return a, err
}

func manyAsks(ctx context.Context, q Querier, withKey bool, sql string, args ...any) ([]*model.Ask, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*model.Ask
	for rows.Next() {
		a, err := scanAsk(rows, withKey)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func askByID(ctx context.Context, q Querier, id string) (*model.Ask, error) {
	return oneAsk(ctx, q, false, `SELECT `+askCols+` FROM asks WHERE id = $1`, id)
}

func askWithKey(ctx context.Context, q Querier, where string, args ...any) (*model.Ask, error) {
	return oneAsk(ctx, q, true, askJoinKey+` WHERE `+where, args...)
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func ptr[T any](v T) *T { return &v }
