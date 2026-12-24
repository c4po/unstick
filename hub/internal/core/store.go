package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/validate"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CancelReasons are the reasons an agent (or the hub) may give when an ask is cancelled.
var CancelReasons = []string{"agent", "answered_locally", "session_ended", "agent_gone", "key_revoked", "key_paused", "device_revoked", "account_deleted"}

// Store owns the asks table and the state machine on top of it.
type Store struct {
	pool    *pgxpool.Pool
	clock   clock.Clock
	cfg     *config.Config
	waiters Waiters
	polls   *pollTracker
	onEvent func(kind string, a *model.Ask)
}

// NewStore builds a store. onEvent is told about "created" and "resolved" asks after the transaction that caused them committed.
func NewStore(pool *pgxpool.Pool, clk clock.Clock, cfg *config.Config, waiters Waiters, onEvent func(kind string, a *model.Ask)) *Store {
	if onEvent == nil {
		onEvent = func(string, *model.Ask) {}
	}
	return &Store{pool: pool, clock: clk, cfg: cfg, waiters: waiters, polls: newPollTracker(), onEvent: onEvent}
}

// Waiters is the registry of long-pollers. One in-process implementation exists today; a Postgres-backed one wakes pollers
// across hub instances.
func (s *Store) Waiters() Waiters { return s.waiters }

func (s *Store) now() int64 { return s.clock.NowMS() }

func (s *Store) deliver(ev event) {
	if ev.kind == "wake" {
		s.waiters.Wake(ev.id, "changed")
		return
	}
	defer func() { _ = recover() }() // notifier problems never break state transitions
	s.onEvent(ev.kind, ev.ask)
}

// ───────────────────────── plumbing ─────────────────────────

// Audit appends to the audit trail. userID and askID may be empty.
func (s *Store) Audit(ctx context.Context, q Querier, userID, askID, event, actor string, data map[string]any) error {
	var raw any
	if data != nil {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		raw = b
	}
	_, err := q.Exec(ctx, `INSERT INTO audit(ts, user_id, ask_id, event, actor, data) VALUES($1,$2,$3,$4,$5,$6)`,
		s.now(), nilIfEmpty(userID), nilIfEmpty(askID), event, nilIfEmpty(actor), raw)
	return err
}

func (s *Store) nextSeq(ctx context.Context, q Querier, userID string) (int64, error) {
	var seq int64
	err := q.QueryRow(ctx, `UPDATE users SET seq = seq + 1 WHERE id = $1 RETURNING seq`, userID).Scan(&seq)
	return seq, err
}

// User loads an account (nil when it does not exist).
func (s *Store) User(ctx context.Context, id string) (*User, error) {
	return loadUser(ctx, s.pool, id)
}

func loadUser(ctx context.Context, q Querier, id string) (*User, error) {
	u, err := scanUser(q.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// IsAway reports whether the user's away mode is on right now.
func (s *Store) IsAway(u *User) bool {
	return u.Away && (u.AwayUntil == nil || *u.AwayUntil > s.now())
}

// ───────────────────────── agent side ─────────────────────────

// GetOwn returns an ask only if it belongs to the key (nil otherwise: the caller answers 404, never revealing other keys' asks).
func (s *Store) GetOwn(ctx context.Context, keyID, id string) (*model.Ask, error) {
	return oneAsk(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE id = $1 AND key_id = $2`, id, keyID)
}

// jsInt mimics JavaScript's `Number(v) | 0 || dflt`: junk and zero give the default.
func jsInt(v string, dflt int) int {
	f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return dflt
	}
	n := int(int32(int64(f)))
	if n == 0 {
		return dflt
	}
	return n
}

func clamp(n, lo, hi int) int { return max(lo, min(hi, n)) }

// ListOwnOpts filters an agent's own asks.
type ListOwnOpts struct {
	Thread string
	Status string // default "pending"; "all" for every status
	Limit  string // raw query value
}

func (s *Store) ListOwn(ctx context.Context, keyID string, o ListOwnOpts) ([]*model.Ask, error) {
	n := clamp(jsInt(o.Limit, 50), 1, 200)
	where := []string{"key_id = $1"}
	args := []any{keyID}
	if o.Thread != "" {
		args = append(args, o.Thread)
		where = append(where, fmt.Sprintf("thread = $%d", len(args)))
	}
	status := o.Status
	if status == "" {
		status = "pending"
	}
	// Postgres cannot compare with a NUL character; no ask has such a thread or status, so the answer is simply "none".
	if strings.ContainsRune(o.Thread, 0) || strings.ContainsRune(status, 0) {
		return []*model.Ask{}, nil
	}
	if status != "all" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	return manyAsks(ctx, s.pool, false, fmt.Sprintf(`SELECT `+askCols+` FROM asks WHERE %s ORDER BY created_at DESC, seq DESC LIMIT %d`, strings.Join(where, " AND "), n), args...)
}

// CreateResult is the outcome of CreateAsk.
type CreateResult struct {
	Row        *model.Ask
	Created    bool
	Superseded *model.Ask
}

// CreateAsk stores a validated ask for key (owned by user). Quota problems are *herr.Error 429, so callers fall back to the local prompt.
func (s *Store) CreateAsk(ctx context.Context, user *User, key *Key, in *model.AskInput) (*CreateResult, error) {
	var res CreateResult
	err := s.inTx(ctx, func(t *txn) error {
		res = CreateResult{}
		now := s.now()
		// Everything below runs under this lock: one account's creations are serialised, so quotas and de-duplication are exact
		// even with several hub instances.
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		// The caller authenticated a moment ago, WITHOUT this lock. A revoke or pause that committed in between must win: it has
		// already cancelled what the key had queued, so an ask created now would stay answerable on a key that no longer exists.
		fresh, err := loadUser(ctx, t, user.ID)
		if err != nil {
			return err
		}
		if fresh == nil {
			return herr.New(401, "unauthorized", "invalid credentials")
		}
		if fresh.Paused {
			return herr.New(409, "paused", "this account is paused (approve off)")
		}
		var keyPaused bool
		var keyRevoked *int64
		var keyHash string
		if err := t.QueryRow(ctx, `SELECT paused, revoked_at, hash FROM keys WHERE id = $1 AND user_id = $2`, key.ID, user.ID).Scan(&keyPaused, &keyRevoked, &keyHash); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return herr.New(401, "unauthorized", "invalid credentials")
			}
			return err
		}
		if keyRevoked != nil && !strings.HasPrefix(keyHash, testSenderMarker) { // the hidden test sender is born revoked
			return herr.New(401, "unauthorized", "invalid credentials")
		}
		if keyPaused {
			return herr.New(403, "key_paused", "this key is paused")
		}
		if in.IdemKey != "" {
			dup, err := oneAsk(ctx, t, false, `SELECT `+askCols+` FROM asks WHERE key_id = $1 AND idem_key = $2`, key.ID, in.IdemKey)
			if err != nil {
				return err
			}
			if dup != nil {
				res = CreateResult{Row: dup}
				return nil
			}
		} else if in.PayloadHash != "" {
			// Same agent re-asking for the exact same thing while it is still pending: reuse, don't spam the phone.
			dup, err := oneAsk(ctx, t, false, `SELECT `+askCols+` FROM asks WHERE key_id = $1 AND status = 'pending' AND payload_hash = $2
				AND COALESCE(thread,'') = $3 AND expires_at > $4`, key.ID, in.PayloadHash, in.Thread, now)
			if err != nil {
				return err
			}
			if dup != nil {
				res = CreateResult{Row: dup}
				return nil
			}
		}
		if err := s.checkQuotas(ctx, t, user, key, now); err != nil {
			return err
		}
		if in.Replaces != "" {
			old, err := oneAsk(ctx, t, false, `SELECT `+askCols+` FROM asks WHERE id = $1 AND key_id = $2`, in.Replaces, key.ID)
			if err != nil {
				return err
			}
			if old != nil && old.Status == "pending" {
				if res.Superseded, err = s.transition(ctx, t, old, "superseded", transOpts{reason: "replaced", actor: key.Name}); err != nil {
					return err
				}
			}
		}
		taken := map[string]bool{}
		rows, err := t.Query(ctx, `SELECT binding_code FROM asks WHERE user_id = $1 AND status = 'pending'`, user.ID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				rows.Close()
				return err
			}
			taken[c] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}

		away := s.IsAway(fresh) // `fresh`, not `user`: the row we were handed may be stale (away mode just changed)
		// Grace period only makes sense for prompts the harness ALSO shows locally (hook-sourced approvals).
		mirrored := in.Type == "approval" && in.Source == "hook"
		pushAfterSec := 0
		switch {
		case away:
		case in.PushAfterSec != nil:
			pushAfterSec = *in.PushAfterSec
		case mirrored:
			pushAfterSec = s.cfg.GraceSec
		}
		seq, err := s.nextSeq(ctx, t, user.ID)
		if err != nil {
			return err
		}
		id := ids.NewAskID()
		var lease *int64
		if in.Mode == "wait" {
			lease = ptr(now + int64(s.cfg.LeaseSec)*1000)
		}
		flags := in.Flags
		if flags == nil {
			flags = []string{}
		}
		var body *string
		if in.Body != "" {
			body = &in.Body
		}
		_, err = t.Exec(ctx, `INSERT INTO asks(id,user_id,key_id,type,source,status,version,seq,title,body,risk,action,options,spec,allow_comment,thread,replaces,
				idem_key,payload_hash,corr,challenge,binding_code,nonce,meta,flags,mode,require_delivery,ttl_sec,max_total_sec,push_after_sec,
				created_at,expires_at,push_at,lease_until)
			VALUES($1,$2,$3,$4,$5,'pending',1,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32)`,
			id, user.ID, key.ID, in.Type, in.Source, seq, in.Title, body, in.Risk, in.Action, in.Options, in.Spec, in.AllowComment,
			nilIfEmpty(in.Thread), nilIfEmpty(in.Replaces), nilIfEmpty(in.IdemKey), nilIfEmpty(in.PayloadHash), nilIfEmpty(in.Corr), nilIfEmpty(in.Challenge),
			ids.NewBindingCode(taken), ids.NewNonce(), in.Meta, flags, in.Mode, in.RequireDelivery, in.TTLSec, in.MaxTotalSec, pushAfterSec,
			now, now+int64(in.TTLSec)*1000, now+int64(pushAfterSec)*1000, lease)
		if err != nil {
			return err
		}
		if err := s.Audit(ctx, t, user.ID, id, "created", key.Name, map[string]any{"type": in.Type, "risk": in.Risk, "push_after_sec": pushAfterSec}); err != nil {
			return err
		}
		row, err := oneAsk(ctx, t, false, `SELECT `+askCols+` FROM asks WHERE id = $1`, id)
		if err != nil {
			return err
		}
		res.Row, res.Created = row, true
		t.emit("created", row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// PendingOfType returns a waiting, unexpired ask of this type from this key, if there is one (the app's test requests use it so
// samples do not pile up).
func (s *Store) PendingOfType(ctx context.Context, keyID, typ string) (*model.Ask, error) {
	return oneAsk(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE key_id = $1 AND type = $2 AND status = 'pending' AND expires_at > $3
		ORDER BY created_at DESC LIMIT 1`, keyID, typ, s.now())
}

func (s *Store) count(ctx context.Context, q Querier, sql string, args ...any) (int, error) {
	var n int
	err := q.QueryRow(ctx, sql, args...).Scan(&n)
	return n, err
}

func (s *Store) checkQuotas(ctx context.Context, q Querier, user *User, key *Key, now int64) error {
	c := s.cfg
	perMin := c.RatePerMin
	if key.RatePerMin != nil {
		perMin = *key.RatePerMin
	}
	if perMin > 0 {
		n, err := s.count(ctx, q, `SELECT COUNT(*) FROM asks WHERE key_id = $1 AND created_at > $2`, key.ID, now-60_000)
		if err != nil {
			return err
		}
		if n >= perMin {
			return herr.New(429, "rate_limited", fmt.Sprintf("max %d asks/minute for this key", perMin)).WithRetryAfter(30)
		}
	}
	daily := c.DailyQuota
	if key.DailyQuota != nil {
		daily = *key.DailyQuota
	}
	if daily > 0 {
		n, err := s.count(ctx, q, `SELECT COUNT(*) FROM asks WHERE key_id = $1 AND created_at > $2`, key.ID, now-86_400_000)
		if err != nil {
			return err
		}
		if n >= daily {
			return herr.New(429, "daily_quota_exceeded", fmt.Sprintf("daily quota of %d asks reached for this key", daily)).WithRetryAfter(3600)
		}
	}
	pk, err := s.count(ctx, q, `SELECT COUNT(*) FROM asks WHERE key_id = $1 AND status = 'pending'`, key.ID)
	if err != nil {
		return err
	}
	if pk >= c.MaxPendingPerKey {
		return herr.New(429, "too_many_pending", fmt.Sprintf("this key already has %d pending asks", pk)).WithRetryAfter(30)
	}
	pu, err := s.count(ctx, q, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND status = 'pending'`, user.ID)
	if err != nil {
		return err
	}
	if pu >= c.MaxPendingPerUsr {
		return herr.New(429, "too_many_pending", fmt.Sprintf("this account already has %d pending asks", pu)).WithRetryAfter(30)
	}
	return nil
}

// MarkUndeliverable records an ask that could not be delivered anywhere (require_delivery) as a terminal row, for audit.
func (s *Store) MarkUndeliverable(ctx context.Context, a *model.Ask) (*model.Ask, error) {
	return s.transitionTx(ctx, a, "undeliverable", transOpts{reason: "no_reachable_device", actor: "system"})
}

// CompleteNotify finishes a one-way notice that has nothing to answer, once it has been delivered.
func (s *Store) CompleteNotify(ctx context.Context, a *model.Ask) (*model.Ask, error) {
	ans := &model.Answer{Action: "accept", OptionIDs: []string{}, By: "system", Via: "system", At: ids.ISO(s.now()), Human: false, Late: false}
	return s.transitionTx(ctx, a, "answered", transOpts{reason: "notified", answer: ans, actor: "system"})
}

// CancelOwn cancels a pending ask of this key (idempotent: a second cancel, a late PostToolUse… return the row as it is).
func (s *Store) CancelOwn(ctx context.Context, keyID, id, reason, actor string) (*model.Ask, error) {
	row, err := s.GetOwn(ctx, keyID, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, herr.New(404, "not_found", "no such ask")
	}
	if reason == "" {
		reason = "agent"
	}
	ok := false
	for _, r := range CancelReasons {
		ok = ok || r == reason
	}
	if !ok {
		return nil, herr.Badf("reason must be one of %s", strings.Join(CancelReasons, ","))
	}
	if row.Status != "pending" {
		return row, nil
	}
	out, err := s.transitionTx(ctx, row, "cancelled", transOpts{reason: reason, actor: actor})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return s.GetOwn(ctx, keyID, id)
	}
	return out, nil
}

// AckOwn records that the agent has seen the final answer.
func (s *Store) AckOwn(ctx context.Context, keyID, id string) (*model.Ask, error) {
	row, err := s.GetOwn(ctx, keyID, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, herr.New(404, "not_found", "no such ask")
	}
	if row.AckedAt == nil {
		if _, err := s.pool.Exec(ctx, `UPDATE asks SET acked_at = $1 WHERE id = $2`, s.now(), id); err != nil {
			return nil, err
		}
	}
	return s.GetOwn(ctx, keyID, id)
}

// CancelAllForKey cancels whatever a revoked/paused key still had queued, and an account deletion's leftovers.
func (s *Store) CancelAllForKey(ctx context.Context, keyID, reason, actor string) error {
	return s.inTx(ctx, func(t *txn) error { return s.cancelAllForKeyTx(ctx, t, keyID, reason, actor) })
}

// cancelAllForKeyTx is CancelAllForKey inside the caller's transaction (so a revoke and its cancellations commit together).
func (s *Store) cancelAllForKeyTx(ctx context.Context, t *txn, keyID, reason, actor string) error {
	rows, err := manyAsks(ctx, t, false, `SELECT `+askCols+` FROM asks WHERE key_id = $1 AND status = 'pending'`, keyID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if _, err := s.transition(ctx, t, r, "cancelled", transOpts{reason: reason, actor: actor}); err != nil {
			return err
		}
	}
	return nil
}

// ───────────────────────── state machine ─────────────────────────

type transOpts struct {
	reason string
	answer *model.Answer
	actor  string
	data   map[string]any
	// leaseBefore, when not zero, makes the transition conditional on the ask's lease STILL being older than this. The scheduler
	// decides "the agent is gone" from a read; an agent that reconnected since then must not be cancelled on stale evidence.
	leaseBefore int64
	// noLiveWaiter makes the transition conditional on no instance holding a long-poll on the ask right now (checked in the same
	// statement, across every instance).
	noLiveWaiter bool
}

func (s *Store) transitionTx(ctx context.Context, a *model.Ask, status string, o transOpts) (*model.Ask, error) {
	var out *model.Ask
	err := s.inTx(ctx, func(t *txn) (err error) {
		out, err = s.transition(ctx, t, a, status, o)
		return err
	})
	return out, err
}

// transition is a conditional UPDATE = atomic first-writer-wins. It returns the new row, or nil if someone got there first.
func (s *Store) transition(ctx context.Context, t *txn, a *model.Ask, status string, o transOpts) (*model.Ask, error) {
	now := s.now()
	seq, err := s.nextSeq(ctx, t, a.UserID)
	if err != nil {
		return nil, err
	}
	actor := o.actor
	if actor == "" {
		actor = "system"
	}
	tag, err := t.Exec(ctx, `UPDATE asks SET status = $1, status_reason = $2, version = version + 1, seq = $3, resolved_at = $4, answer = $5
		WHERE id = $6 AND status = 'pending' AND ($7::bigint = 0 OR lease_until < $7)
		  AND (NOT $8::boolean OR NOT EXISTS (SELECT 1 FROM ask_waiters w WHERE w.ask_id = asks.id AND w.expires_at > $4))`,
		status, nilIfEmpty(o.reason), seq, now, o.answer, a.ID, o.leaseBefore, o.noLiveWaiter)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, nil
	}
	data := map[string]any{"reason": nilIfEmpty(o.reason)}
	for k, v := range o.data {
		data[k] = v
	}
	if err := s.Audit(ctx, t, a.UserID, a.ID, status, actor, data); err != nil {
		return nil, err
	}
	row, err := askByID(ctx, t, a.ID)
	if err != nil {
		return nil, err
	}
	t.wake(a.ID)
	t.emit("resolved", row)
	return row, nil
}

// AnswerResult is the outcome of a successful Answer.
type AnswerResult struct {
	Row    *model.Ask
	Replay bool
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		return "[object Object]"
	}
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Answer records a human's answer. `device` is the authenticated phone/watch, `user` its owner. Everything about concurrency
// lives here: first answer wins, the same idempotency key replays, a stale view gets 409.
func (s *Store) Answer(ctx context.Context, user *User, device *Device, id string, body map[string]any) (*AnswerResult, error) {
	var res *AnswerResult
	var outErr error // returned AFTER the commit: the audit and late-answer rows below must persist even when the answer is refused
	err := s.inTx(ctx, func(t *txn) error {
		res, outErr = nil, nil
		row, err := askWithKey(ctx, t, `asks.id = $1 AND asks.user_id = $2`, id, user.ID)
		if err != nil {
			return err
		}
		if row == nil || row.PushedAt == nil { // never-pushed asks are invisible to devices
			outErr = herr.New(404, "not_found", "no such ask")
			return nil
		}
		idem := ""
		if v, ok := body["idempotency_key"].(string); ok {
			idem = truncRunes(v, 128)
		}
		state := func() any {
			cur, err := askWithKey(ctx, t, `asks.id = $1`, id)
			if err != nil || cur == nil {
				return nil
			}
			return MakeDeviceView(cur, s.now())
		}
		conflict := func(status string) *herr.Error {
			return herr.New(409, "already_"+status, "this ask is already "+status).WithState(state())
		}

		if row.Status != "pending" {
			if row.Status == "answered" && idem != "" && row.Answer != nil && row.Answer.Idem == idem && row.Answer.DeviceID == device.ID {
				res = &AnswerResult{Row: row, Replay: true}
				return nil
			}
			if row.Status == "expired" || (row.Status == "cancelled" && row.StatusReason != nil && *row.StatusReason == "agent_gone") {
				if err := s.recordLate(ctx, t, row, device, body); err != nil {
					return err
				}
			}
			outErr = conflict(row.Status)
			return nil
		}
		if row.ExpiresAt <= s.now() {
			if _, err := s.transition(ctx, t, row, "expired", transOpts{actor: "system"}); err != nil {
				return err
			}
			cur, err := askByID(ctx, t, id)
			if err != nil {
				return err
			}
			if err := s.recordLate(ctx, t, cur, device, body); err != nil {
				return err
			}
			outErr = herr.New(409, "already_expired", "this ask has expired; the agent has already fallen back to its local prompt").WithState(state())
			return nil
		}
		nonce, _ := body["nonce"].(string)
		if _, isStr := body["nonce"].(string); !isStr || !ids.SafeEqual(row.Nonce, nonce) {
			if err := s.Audit(ctx, t, user.ID, id, "bad_nonce", "device:"+device.ID, nil); err != nil {
				return err
			}
			outErr = herr.New(403, "bad_nonce", "nonce does not match this ask")
			return nil
		}
		if ev, present := body["expected_version"]; present {
			if f, ok := ev.(float64); !ok || f != float64(row.Version) {
				outErr = herr.New(409, "version_conflict", "the ask changed since you loaded it").WithState(state())
				return nil
			}
		}
		ans, err := validate.Answer(row, body)
		if err != nil {
			outErr = err
			return nil
		}
		full := *ans
		full.By = "iphone"
		if b, ok := body["by"].(string); ok {
			full.By = truncRunes(b, 32)
		}
		full.Via = "app"
		if v, ok := body["via"].(string); ok && (v == "notification" || v == "app" || v == "siri" || v == "link") {
			full.Via = v
		}
		full.At, full.Human, full.Late, full.DeviceID, full.Idem = ids.ISO(s.now()), true, false, device.ID, idem
		updated, err := s.transition(ctx, t, row, "answered", transOpts{answer: &full, actor: "device:" + device.ID, data: map[string]any{"action": ans.Action}})
		if err != nil {
			return err
		}
		if updated == nil { // lost the race to another device: report the winner's state
			cur, err := askByID(ctx, t, id)
			if err != nil {
				return err
			}
			outErr = conflict(cur.Status)
			return nil
		}
		res = &AnswerResult{Row: updated}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if outErr != nil {
		return nil, outErr
	}
	return res, nil
}

func (s *Store) recordLate(ctx context.Context, q Querier, row *model.Ask, device *Device, body map[string]any) error {
	late := row.LateAnswers
	if len(late) >= 5 {
		return nil
	}
	late = append(late, model.LateAnswer{At: ids.ISO(s.now()), DeviceID: device.ID, Action: truncRunes(asString(body["action"]), 16)})
	if _, err := q.Exec(ctx, `UPDATE asks SET late_answers = $1 WHERE id = $2`, late, row.ID); err != nil {
		return err
	}
	return s.Audit(ctx, q, row.UserID, row.ID, "late_answer", "device:"+device.ID, nil)
}

// Receipt records that a device received ("delivered") or looked at ("seen") an ask.
func (s *Store) Receipt(ctx context.Context, user *User, id, kind string) error {
	if kind != "delivered" && kind != "seen" {
		return herr.BadRequest("kind must be delivered|seen")
	}
	row, err := oneAsk(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE id = $1 AND user_id = $2`, id, user.ID)
	if err != nil {
		return err
	}
	if row == nil || row.PushedAt == nil {
		return herr.New(404, "not_found", "no such ask")
	}
	now := s.now()
	if kind == "delivered" && row.DeliveredAt == nil {
		_, err = s.pool.Exec(ctx, `UPDATE asks SET delivered_at = $1 WHERE id = $2`, now, id)
	}
	if kind == "seen" {
		if row.SeenAt == nil {
			_, err = s.pool.Exec(ctx, `UPDATE asks SET seen_at = $1 WHERE id = $2`, now, id)
		}
		if err == nil && row.DeliveredAt == nil {
			_, err = s.pool.Exec(ctx, `UPDATE asks SET delivered_at = $1 WHERE id = $2`, now, id)
		}
	}
	return err
}

// ───────────────────────── device side ─────────────────────────

// DeviceList is a page of asks for a device.
type DeviceList struct {
	Rows    []*model.Ask
	HasMore bool
	NextSeq int64
	UserSeq int64
}

// ListForDeviceOpts selects asks for a device.
type ListForDeviceOpts struct {
	Status   string // default "pending"; "all"
	AfterSeq string // raw query value; "" = not given
	HasAfter bool
	Limit    string
}

const deviceBase = askJoinKey + ` WHERE asks.user_id = $1 AND asks.pushed_at IS NOT NULL`

// ListForDevice returns only asks that have actually been pushed ("visible"): while an ask sits in its grace period, or if it
// was answered at the computer first, the phone never hears about it.
func (s *Store) ListForDevice(ctx context.Context, userID string, o ListForDeviceOpts) (*DeviceList, error) {
	n := clamp(jsInt(o.Limit, 100), 1, 200)
	u, err := s.User(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &DeviceList{}
	if u != nil {
		out.UserSeq = u.Seq
	}
	status := o.Status
	if status == "" {
		status = "pending"
	}
	if !o.HasAfter && strings.ContainsRune(status, 0) {
		return out, nil // see ListOwn: no ask has a status with a NUL in it
	}
	switch {
	case o.HasAfter:
		after := int64(jsInt(o.AfterSeq, 0))
		rows, err := manyAsks(ctx, s.pool, true, fmt.Sprintf(deviceBase+` AND asks.seq > $2 ORDER BY asks.seq ASC LIMIT %d`, n+1), userID, after)
		if err != nil {
			return nil, err
		}
		out.HasMore = len(rows) > n
		if out.HasMore {
			rows = rows[:n]
		}
		out.Rows = rows
		out.NextSeq = after
		if len(rows) > 0 {
			out.NextSeq = rows[len(rows)-1].Seq
		}
	case status == "pending":
		out.Rows, err = manyAsks(ctx, s.pool, true, fmt.Sprintf(deviceBase+` AND asks.status = 'pending' AND asks.expires_at > $2 ORDER BY asks.created_at DESC, asks.seq DESC LIMIT %d`, n), userID, s.now())
	case status == "all":
		out.Rows, err = manyAsks(ctx, s.pool, true, fmt.Sprintf(deviceBase+` ORDER BY asks.created_at DESC, asks.seq DESC LIMIT %d`, n), userID)
	default:
		out.Rows, err = manyAsks(ctx, s.pool, true, fmt.Sprintf(deviceBase+` AND asks.status = $2 ORDER BY asks.created_at DESC, asks.seq DESC LIMIT %d`, n), userID, status)
	}
	return out, err
}

// GetForDevice returns a pushed ask of this user (with its key's name), or nil.
func (s *Store) GetForDevice(ctx context.Context, userID, id string) (*model.Ask, error) {
	return askWithKey(ctx, s.pool, `asks.id = $1 AND asks.user_id = $2 AND asks.pushed_at IS NOT NULL`, id, userID)
}

// ───────────────────────── waiting ─────────────────────────

// TouchLease extends the agent's lease: a held connection proves the agent is alive, and every agent read extends it.
func (s *Store) TouchLease(ctx context.Context, a *model.Ask) error {
	if a.Status != "pending" || a.LeaseUntil == nil {
		return nil
	}
	_, err := s.pool.Exec(ctx, `UPDATE asks SET lease_until = $1 WHERE id = $2`, s.now()+int64(s.cfg.LeaseSec)*1000, a.ID)
	return err
}

type pollState struct{ last, interval int64 }

type pollTracker struct {
	mu sync.Mutex
	m  map[string]*pollState
}

func newPollTracker() *pollTracker { return &pollTracker{m: map[string]*pollState{}} }

// CheckPollInterval makes wait=0 pollers respect `interval`: faster polls get 429 slow_down (and a longer interval each time).
func (s *Store) CheckPollInterval(id string) error {
	now := s.now()
	base := int64(s.cfg.PollIntervalSec) * 1000
	s.polls.mu.Lock()
	defer s.polls.mu.Unlock()
	p := s.polls.m[id]
	if p != nil && now-p.last < p.interval {
		p.interval += base // back off by one base interval each time
		p.last = now
		e := herr.New(429, "slow_down", fmt.Sprintf("poll slower: interval is now %gs", float64(p.interval)/1000)).WithRetryAfter(int(math.Ceil(float64(p.interval) / 1000)))
		e.Interval = int(p.interval / 1000)
		return e
	}
	interval := base
	if p != nil {
		interval = p.interval
	}
	s.polls.m[id] = &pollState{last: now, interval: interval}
	if len(s.polls.m) > 5000 {
		for k := range s.polls.m { // drop an arbitrary entry
			delete(s.polls.m, k)
			break
		}
	}
	return nil
}

// ───────────────────────── scheduler steps ─────────────────────────

// ExpireDue expires every pending ask whose time is up.
func (s *Store) ExpireDue(ctx context.Context) ([]*model.Ask, error) {
	due, err := manyAsks(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE status = 'pending' AND expires_at <= $1`, s.now())
	if err != nil {
		return nil, err
	}
	return s.transitionAll(ctx, due, "expired", transOpts{actor: "system"})
}

func (s *Store) transitionAll(ctx context.Context, rows []*model.Ask, status string, o transOpts) ([]*model.Ask, error) {
	var out []*model.Ask
	for _, r := range rows {
		got, err := s.transitionTx(ctx, r, status, o)
		if err != nil {
			return out, err
		}
		if got != nil {
			out = append(out, got)
		}
	}
	return out, nil
}

// RenewLeases gives every ask whose lease ALREADY ran out one more full lease from now. It runs when an instance starts: after an
// outage nobody can have been holding a connection, so every lease looks expired although the agents are alive and about to
// reconnect; agents that really died are cancelled one lease later. Leases still running are left alone, so a pod restarting in a
// rolling update does not stretch the lease of every other agent in the cluster.
func (s *Store) RenewLeases(ctx context.Context) error {
	now := s.now()
	_, err := s.pool.Exec(ctx, `UPDATE asks SET lease_until = $1 WHERE status = 'pending' AND lease_until IS NOT NULL AND lease_until < $2`,
		now+int64(s.cfg.LeaseSec)*1000, now)
	return err
}

// OverdueLeases lists the pending asks whose agent looks gone: the lease ran out and no instance holds a long-poll on them.
func (s *Store) OverdueLeases(ctx context.Context) ([]*model.Ask, error) {
	return manyAsks(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE status = 'pending' AND lease_until IS NOT NULL AND lease_until < $1
		AND NOT EXISTS (SELECT 1 FROM ask_waiters w WHERE w.ask_id = asks.id AND w.expires_at > $1)`, s.now())
}

// CancelGone cancels asks OverdueLeases returned (agent_gone). Each cancellation re-checks, in its own statement, that the lease is
// STILL over and nobody is waiting: an agent that reconnected since the list was read is not cancelled on stale evidence.
func (s *Store) CancelGone(ctx context.Context, rows []*model.Ask) ([]*model.Ask, error) {
	return s.transitionAll(ctx, rows, "cancelled", transOpts{reason: "agent_gone", actor: "system", leaseBefore: s.now(), noLiveWaiter: true})
}

// ExpireLeases cancels asks whose agent vanished without cancelling (killed, crashed, network gone).
func (s *Store) ExpireLeases(ctx context.Context) ([]*model.Ask, error) {
	rows, err := s.OverdueLeases(ctx)
	if err != nil {
		return nil, err
	}
	return s.CancelGone(ctx, rows)
}

// PruneWaiters removes claims whose time is up (instances that crashed). They no longer count either way; this only keeps the table small.
func (s *Store) PruneWaiters(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM ask_waiters WHERE expires_at < $1`, s.now())
	return err
}

// TakePushDue makes asks whose grace period is over visible to the user's devices and returns them (to be pushed).
func (s *Store) TakePushDue(ctx context.Context) ([]*model.Ask, error) {
	rows, err := manyAsks(ctx, s.pool, false, `SELECT `+askCols+` FROM asks WHERE status = 'pending' AND pushed_at IS NULL AND push_at <= $1 ORDER BY created_at`, s.now())
	if err != nil {
		return nil, err
	}
	var out []*model.Ask
	for _, r := range rows {
		p, err := s.MarkPushed(ctx, r.ID)
		if err != nil {
			return out, err
		}
		if p != nil {
			out = append(out, p)
		}
	}
	return out, nil
}

// MarkPushed claims an ask for delivery. It returns nil when it is no longer pending or somebody else already claimed it, which
// makes the claim safe when several hub instances run the scheduler.
func (s *Store) MarkPushed(ctx context.Context, id string) (*model.Ask, error) {
	var out *model.Ask
	err := s.inTx(ctx, func(t *txn) error {
		out = nil
		row, err := askByID(ctx, t, id)
		if err != nil {
			return err
		}
		if row == nil || row.Status != "pending" || row.PushedAt != nil {
			return nil
		}
		seq, err := s.nextSeq(ctx, t, row.UserID)
		if err != nil {
			return err
		}
		tag, err := t.Exec(ctx, `UPDATE asks SET pushed_at = $1, seq = $2 WHERE id = $3 AND status = 'pending' AND pushed_at IS NULL`, s.now(), seq, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		if err := s.Audit(ctx, t, row.UserID, id, "pushed", "system", nil); err != nil {
			return err
		}
		out, err = askByID(ctx, t, id)
		return err
	})
	return out, err
}

// TakeReminders claims the asks that are due one louder reminder: high-risk, pushed, still unread. Reading ("seen") stops reminders.
func (s *Store) TakeReminders(ctx context.Context) ([]*model.Ask, error) {
	if s.cfg.RemindSec <= 0 {
		return nil, nil
	}
	now := s.now()
	rows, err := manyAsks(ctx, s.pool, false, `UPDATE asks SET reminded_at = $1
		WHERE status = 'pending' AND risk = 'high' AND pushed_at IS NOT NULL AND reminded_at IS NULL AND seen_at IS NULL
		  AND pushed_at + $2 <= $1 AND expires_at - $1 > 15000
		RETURNING `+strings.ReplaceAll(askCols, "asks.", ""), now, int64(s.cfg.RemindSec)*1000)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if err := s.Audit(ctx, s.pool, r.UserID, r.ID, "reminded", "system", nil); err != nil {
			return rows, err
		}
	}
	return rows, nil
}

// PendingCount is the number of pending asks an account has.
func (s *Store) PendingCount(ctx context.Context, userID string) (int, error) {
	return s.count(ctx, s.pool, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND status = 'pending'`, userID)
}

// Pool exposes the connection pool for collaborators that write audit rows outside a transaction.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }
