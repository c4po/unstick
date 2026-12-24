package core

import (
	"context"
	"encoding/base64"
	"errors"
	"regexp"
	"strings"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/text"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const rotationOverlapMS = 24 * 3600 * 1000 // the old key keeps working for 24 h after a rotation

// TestSenderName is the name the hidden sender of the app's "send a test request" is shown under.
const TestSenderName = "Unstick test"

// Accounts manages users, devices and send-keys.
//
//	hub_id      routing only, not a secret
//	agent key   `ahk_…`, Basic hub_id:key — create/read/cancel its OWN asks, nothing else
//	device cred `dvc_…`, Bearer — answer asks, manage keys/devices/account
//
// Authentication failures of every kind become one identical 401 in the HTTP layer.
type Accounts struct {
	pool  *pgxpool.Pool
	clock clock.Clock
	store *Store
	cfg   *config.Config
}

// NewAccounts builds the account manager.
func NewAccounts(pool *pgxpool.Pool, clk clock.Clock, store *Store, cfg *config.Config) *Accounts {
	return &Accounts{pool: pool, clock: clk, store: store, cfg: cfg}
}

func (a *Accounts) now() int64 { return a.clock.NowMS() }

func (a *Accounts) inTx(ctx context.Context, fn func(t *txn) error) error {
	return a.store.inTx(ctx, fn)
}

// ───────────────────────── sign-up ─────────────────────────

// Registration is what a new account gets. The secrets are shown once.
type Registration struct {
	User       *User
	HubID      string // formatted
	KeyID      string
	KeyName    string
	KeyScope   string
	KeySecret  string
	DeviceID   string
	DeviceCred string
}

// RegisterOpts are the optional details of the first device.
type RegisterOpts struct {
	DeviceName string
	ApnsToken  string
	ApnsEnv    string
	KeyName    string
}

// Register creates a user, a primary send-key and the first device credential.
func (a *Accounts) Register(ctx context.Context, o RegisterOpts) (*Registration, error) {
	if o.KeyName == "" {
		o.KeyName = "default"
	}
	var out *Registration
	err := a.inTx(ctx, func(t *txn) error {
		now := a.now()
		userID := ids.NewID("usr")
		var hubID string
		for i := 0; i < 20; i++ {
			hubID = ids.NewHubID()
			var one int
			err := t.QueryRow(ctx, `SELECT 1 FROM users WHERE hub_id = $1`, hubID).Scan(&one)
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
		}
		if _, err := t.Exec(ctx, `INSERT INTO users(id, hub_id, created_at, last_seen_at) VALUES($1,$2,$3,$3)`, userID, hubID, now); err != nil {
			return err
		}
		key, err := a.insertKey(ctx, t, userID, o.KeyName, "ask", nil, nil, now)
		if err != nil {
			return err
		}
		dev, err := a.insertDevice(ctx, t, userID, o.DeviceName, o.ApnsToken, o.ApnsEnv, now)
		if err != nil {
			return err
		}
		if err := a.store.Audit(ctx, t, userID, "", "registered", "system", nil); err != nil {
			return err
		}
		u, err := loadUser(ctx, t, userID)
		if err != nil {
			return err
		}
		out = &Registration{User: u, HubID: ids.FormatHubID(hubID), KeyID: key.id, KeyName: key.name, KeyScope: key.scope, KeySecret: key.secret,
			DeviceID: dev.id, DeviceCred: dev.credential}
		return nil
	})
	return out, err
}

type newKey struct{ id, name, scope, secret string }

func (a *Accounts) insertKey(ctx context.Context, q Querier, userID, name, scope string, rate, daily *int, now int64) (*newKey, error) {
	secret := ids.NewAgentKey()
	id := ids.NewID("key")
	_, err := q.Exec(ctx, `INSERT INTO keys(id, user_id, name, scope, hash, rate_per_min, daily_quota, created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		id, userID, name, scope, ids.SHA256Hex(secret), rate, daily, now)
	return &newKey{id: id, name: name, scope: scope, secret: secret}, err
}

type newDevice struct{ id, credential string }

func (a *Accounts) insertDevice(ctx context.Context, q Querier, userID, name, token, env string, now int64) (*newDevice, error) {
	cred := ids.NewDeviceCredential()
	id := ids.NewID("dev")
	_, err := q.Exec(ctx, `INSERT INTO devices(id, user_id, name, cred_hash, apns_token, apns_env, created_at, last_seen_at) VALUES($1,$2,$3,$4,$5,$6,$7,$7)`,
		id, userID, nilIfEmpty(name), ids.SHA256Hex(cred), nilIfEmpty(token), nilIfEmpty(env), now)
	return &newDevice{id: id, credential: cred}, err
}

// testSenderMarker prefixes the hash column of the hidden test-sender key (see TestSender).
const testSenderMarker = "internal:test-sender:"

// TestSender returns the hidden key the app's test requests are attributed to ("Unstick test"). It was born revoked: nobody holds
// a secret for it, nothing can authenticate as it and the key list does not show it, but an ask needs a key to belong to.
func (a *Accounts) TestSender(ctx context.Context, user *User) (*Key, error) {
	marker := testSenderMarker + user.ID // not a SHA-256 hex digest, so no credential can ever hash to it
	var out *Key
	err := a.inTx(ctx, func(t *txn) error {
		// Two first test requests at once must find ONE key, not race to insert it.
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		have, err := scanKey(t.QueryRow(ctx, `SELECT `+keyCols+` FROM keys WHERE user_id = $1 AND hash = $2`, user.ID, marker))
		if err == nil {
			out = have
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id := ids.NewID("key")
		now := a.now()
		if _, err := t.Exec(ctx, `INSERT INTO keys(id, user_id, name, scope, hash, created_at, revoked_at) VALUES($1,$2,$3,'ask',$4,$5,$5)`,
			id, user.ID, TestSenderName, marker, now); err != nil {
			return err
		}
		out, err = scanKey(t.QueryRow(ctx, `SELECT `+keyCols+` FROM keys WHERE id = $1`, id))
		return err
	})
	return out, err
}

// ───────────────────────── authentication ─────────────────────────

// Auth is the result of authenticating a request.
type Auth struct {
	OK     bool
	Kind   string // "agent" | "device"
	User   *User
	Key    *Key
	Device *Device
	HubID  string // the hub id the caller claimed (agents), for the per-account failure budget
}

var (
	basicRe  = regexp.MustCompile(`(?i)^Basic\s+([A-Za-z0-9+/=_-]+)$`)
	bearerRe = regexp.MustCompile(`^Bearer\s+(dvc_[A-Za-z0-9_-]{20,})$`)
)

// lenientBase64 mimics Node's Buffer.from(s, "base64"): either alphabet, padding optional.
func lenientBase64(s string) string {
	s = strings.TrimRight(s, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return string(b)
		}
	}
	return ""
}

// AuthAgent checks `Authorization: Basic base64(hub_id:key)`. Hit and miss do the same work, and every failure looks the same.
func (a *Accounts) AuthAgent(ctx context.Context, header, ip string) (*Auth, error) {
	hubID, secret := "", ""
	if m := basicRe.FindStringSubmatch(header); m != nil {
		dec := lenientBase64(m[1])
		if i := strings.Index(dec, ":"); i > 0 {
			if id, ok := ids.NormalizeHubID(dec[:i]); ok {
				hubID = id
			}
			secret = dec[i+1:]
		}
	}
	hash := ids.SHA256Hex(secret)
	now := a.now()
	var user *User
	var key *Key
	if hubID != "" {
		u, err := scanUser(a.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE hub_id = $1`, hubID))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		user = u
	}
	if user != nil {
		k, err := scanKey(a.pool.QueryRow(ctx, `SELECT `+keyCols+` FROM keys WHERE user_id = $1 AND revoked_at IS NULL AND (hash = $2 OR (prev_hash = $2 AND prev_expires_at > $3))`,
			user.ID, hash, now))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		key = k
	}
	// The secret is a 256-bit random value looked up by its SHA-256, so there is no useful timing signal.
	if key == nil || !strings.HasPrefix(secret, "ahk_") {
		return &Auth{OK: false, HubID: hubID}, nil
	}
	if key.LastUsedAt == nil || now-*key.LastUsedAt > 60_000 {
		if _, err := a.pool.Exec(ctx, `UPDATE keys SET last_used_at = $1, last_used_ip = $2 WHERE id = $3`, now, nilIfEmpty(ip), key.ID); err != nil {
			return nil, err
		}
		if _, err := a.pool.Exec(ctx, `UPDATE users SET last_seen_at = $1 WHERE id = $2`, now, user.ID); err != nil {
			return nil, err
		}
	}
	return &Auth{OK: true, Kind: "agent", User: user, Key: key, HubID: hubID}, nil
}

// AuthDevice checks `Authorization: Bearer dvc_…`.
func (a *Accounts) AuthDevice(ctx context.Context, header string) (*Auth, error) {
	m := bearerRe.FindStringSubmatch(header)
	cred := ""
	if m != nil {
		cred = m[1]
	}
	var dev *Device
	if m != nil {
		d, err := scanDevice(a.pool.QueryRow(ctx, `SELECT `+deviceCols+` FROM devices WHERE cred_hash = $1 AND revoked_at IS NULL`, ids.SHA256Hex(cred)))
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		dev = d
	}
	if dev == nil {
		return &Auth{OK: false}, nil
	}
	now := a.now()
	if dev.LastSeenAt == nil || now-*dev.LastSeenAt > 60_000 {
		if _, err := a.pool.Exec(ctx, `UPDATE devices SET last_seen_at = $1 WHERE id = $2`, now, dev.ID); err != nil {
			return nil, err
		}
		if _, err := a.pool.Exec(ctx, `UPDATE users SET last_seen_at = $1 WHERE id = $2`, now, dev.UserID); err != nil {
			return nil, err
		}
	}
	u, err := a.store.User(ctx, dev.UserID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return &Auth{OK: false}, nil
	}
	return &Auth{OK: true, Kind: "device", User: u, Device: dev}, nil
}

// ───────────────────────── keys ─────────────────────────

// KeyView is the public description of a key (never its secret).
type KeyView struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Scope         string  `json:"scope"`
	Paused        bool    `json:"paused"`
	RatePerMin    *int    `json:"rate_per_min"`
	DailyQuota    *int    `json:"daily_quota"`
	CreatedAt     string  `json:"created_at"`
	LastUsedAt    *string `json:"last_used_at"`
	LastUsedIP    *string `json:"last_used_ip"`
	RotatingUntil *string `json:"rotating_until"`
}

// MakeKeyView renders a key.
func (a *Accounts) MakeKeyView(k *Key) KeyView {
	v := KeyView{ID: k.ID, Name: k.Name, Scope: k.Scope, Paused: k.Paused, RatePerMin: k.RatePerMin, DailyQuota: k.DailyQuota,
		CreatedAt: ids.ISO(k.CreatedAt), LastUsedAt: isoPtr(k.LastUsedAt), LastUsedIP: k.LastUsedIP}
	if k.PrevExpiresAt != nil && *k.PrevExpiresAt > a.now() {
		v.RotatingUntil = isoPtr(k.PrevExpiresAt)
	}
	return v
}

func keyName(v any) (string, error) {
	s, _ := v.(string)
	t := text.SafeText(strings.TrimSpace(s), 64).Text
	if t == "" {
		return "", herr.BadRequest("name is required (1..64 characters)")
	}
	return t, nil
}

// optionalLimit validates rate_per_min / daily_quota: absent or null, or an integer in 1..100000.
func optionalLimit(body map[string]any, field string) (*int, error) {
	v, ok := body[field]
	if !ok || v == nil {
		return nil, nil
	}
	f, isNum := v.(float64)
	if !isNum || f != float64(int(f)) || f < 1 || f > 100_000 {
		return nil, herr.Badf("%s must be an integer in 1..100000", field)
	}
	return ptr(int(f)), nil
}

// NewKeyResult is a freshly created key; the secret is shown once.
type NewKeyResult struct{ ID, Name, Scope, Secret string }

// CreateKey makes a new send-key from a request body {name, scope?, rate_per_min?, daily_quota?}.
func (a *Accounts) CreateKey(ctx context.Context, user *User, body map[string]any) (*NewKeyResult, error) {
	scope := "ask"
	if v, present := body["scope"]; present {
		s, _ := v.(string)
		if s != "ask" && s != "notify_only" {
			return nil, herr.BadRequest("scope must be ask|notify_only")
		}
		scope = s
	}
	name, err := keyName(body["name"])
	if err != nil {
		return nil, err
	}
	rate, err := optionalLimit(body, "rate_per_min")
	if err != nil {
		return nil, err
	}
	daily, err := optionalLimit(body, "daily_quota")
	if err != nil {
		return nil, err
	}
	var out *NewKeyResult
	err = a.inTx(ctx, func(t *txn) error {
		if err := lockUser(ctx, t, user.ID); err != nil { // the cap and the name check must see every concurrent create
			return err
		}
		rows, err := t.Query(ctx, `SELECT name FROM keys WHERE user_id = $1 AND revoked_at IS NULL`, user.ID)
		if err != nil {
			return err
		}
		var live []string
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return err
			}
			live = append(live, n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(live) >= a.cfg.MaxKeysPerUser {
			return herr.New(429, "too_many_keys", "at most "+itoa(a.cfg.MaxKeysPerUser)+" active keys")
		}
		for _, n := range live {
			if n == name {
				return herr.New(409, "name_taken", "a key with this name already exists")
			}
		}
		k, err := a.insertKey(ctx, t, user.ID, name, scope, rate, daily, a.now())
		if err != nil {
			return err
		}
		if err := a.store.Audit(ctx, t, user.ID, "", "key_created", "device", map[string]any{"key": name, "scope": scope}); err != nil {
			return err
		}
		out = &NewKeyResult{ID: k.id, Name: k.name, Scope: k.scope, Secret: k.secret}
		return nil
	})
	return out, err
}

func (a *Accounts) ownKey(ctx context.Context, q Querier, user *User, id string) (*Key, error) {
	k, err := scanKey(q.QueryRow(ctx, `SELECT `+keyCols+` FROM keys WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, user.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, herr.New(404, "not_found", "no such key")
	}
	return k, err
}

// ListKeys returns the user's live keys (the hidden test sender is revoked, so it never shows).
func (a *Accounts) ListKeys(ctx context.Context, user *User) ([]KeyView, error) {
	rows, err := a.pool.Query(ctx, `SELECT `+keyCols+` FROM keys WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at, ord`, user.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KeyView{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a.MakeKeyView(k))
	}
	return out, rows.Err()
}

// RotateResult is a rotated key's new secret.
type RotateResult struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Secret           string `json:"secret"`
	OldKeyValidUntil string `json:"old_key_valid_until"`
}

// RotateKey issues a new secret; the old one keeps working for 24 hours.
func (a *Accounts) RotateKey(ctx context.Context, user *User, id string) (*RotateResult, error) {
	var out *RotateResult
	err := a.inTx(ctx, func(t *txn) error {
		if err := lockUser(ctx, t, user.ID); err != nil { // two rotations must not both start from the same "current" hash
			return err
		}
		k, err := a.ownKey(ctx, t, user, id)
		if err != nil {
			return err
		}
		secret := ids.NewAgentKey()
		until := a.now() + rotationOverlapMS
		if _, err := t.Exec(ctx, `UPDATE keys SET hash = $1, prev_hash = $2, prev_expires_at = $3 WHERE id = $4`, ids.SHA256Hex(secret), k.Hash, until, id); err != nil {
			return err
		}
		if err := a.store.Audit(ctx, t, user.ID, "", "key_rotated", "device", map[string]any{"key": k.Name}); err != nil {
			return err
		}
		out = &RotateResult{ID: id, Name: k.Name, Secret: secret, OldKeyValidUntil: ids.ISO(until)}
		return nil
	})
	return out, err
}

// PauseKey pauses or resumes a key; pausing cancels what it still had queued. The change and the cancellations commit together,
// under the account lock, so a create that raced with it either lands before (and is cancelled) or sees the pause.
func (a *Accounts) PauseKey(ctx context.Context, user *User, id string, paused bool) (*KeyView, error) {
	var out *KeyView
	err := a.inTx(ctx, func(t *txn) error {
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		k, err := a.ownKey(ctx, t, user, id)
		if err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `UPDATE keys SET paused = $1 WHERE id = $2`, paused, id); err != nil {
			return err
		}
		ev := "key_resumed"
		if paused {
			ev = "key_paused"
		}
		if err := a.store.Audit(ctx, t, user.ID, "", ev, "device", map[string]any{"key": k.Name}); err != nil {
			return err
		}
		if paused {
			if err := a.store.cancelAllForKeyTx(ctx, t, id, "key_paused", "system"); err != nil {
				return err
			}
		}
		k.Paused = paused
		v := a.MakeKeyView(k)
		out = &v
		return nil
	})
	return out, err
}

// RevokeKey permanently disables a key and cancels everything it still had queued (same guarantees as PauseKey).
func (a *Accounts) RevokeKey(ctx context.Context, user *User, id string) error {
	return a.inTx(ctx, func(t *txn) error {
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		k, err := a.ownKey(ctx, t, user, id)
		if err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `UPDATE keys SET revoked_at = $1, prev_hash = NULL, prev_expires_at = NULL WHERE id = $2`, a.now(), id); err != nil {
			return err
		}
		if err := a.store.Audit(ctx, t, user.ID, "", "key_revoked", "device", map[string]any{"key": k.Name}); err != nil {
			return err
		}
		return a.store.cancelAllForKeyTx(ctx, t, id, "key_revoked", "system")
	})
}

// ───────────────────────── devices ─────────────────────────

// DeviceInfo is the public description of a device.
type DeviceInfo struct {
	ID         string  `json:"id"`
	Name       *string `json:"name"`
	ApnsEnv    *string `json:"apns_env"`
	Reachable  bool    `json:"reachable"`
	CreatedAt  string  `json:"created_at"`
	LastSeenAt *string `json:"last_seen_at"`
	Current    *bool   `json:"current,omitempty"`
}

func deviceInfo(d *Device) DeviceInfo {
	return DeviceInfo{ID: d.ID, Name: d.Name, ApnsEnv: d.ApnsEnv, Reachable: d.ApnsToken != nil && *d.ApnsToken != "",
		CreatedAt: ids.ISO(d.CreatedAt), LastSeenAt: isoPtr(d.LastSeenAt)}
}

// ListDevices returns the user's live devices; current marks the caller's own.
func (a *Accounts) ListDevices(ctx context.Context, user *User, currentID string) ([]DeviceInfo, error) {
	rows, err := a.pool.Query(ctx, `SELECT `+deviceCols+` FROM devices WHERE user_id = $1 AND revoked_at IS NULL ORDER BY created_at, ord`, user.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeviceInfo{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		info := deviceInfo(d)
		if currentID != "" {
			info.Current = ptr(d.ID == currentID)
		}
		out = append(out, info)
	}
	return out, rows.Err()
}

var apnsTokenRe = regexp.MustCompile(`^[0-9a-fA-F]{32,200}$`)

// ValidApnsToken reports whether s looks like an APNs device token.
func ValidApnsToken(s string) bool { return apnsTokenRe.MatchString(s) }

// SetApnsToken stores the device's push token. A token belongs to exactly one device.
func (a *Accounts) SetApnsToken(ctx context.Context, device *Device, body map[string]any) error {
	tok, _ := body["apns_token"].(string)
	if !ValidApnsToken(tok) {
		return herr.BadRequest("apns_token must be a hex string")
	}
	env, _ := body["apns_env"].(string)
	if env != "sandbox" && env != "production" {
		return herr.BadRequest("apns_env must be sandbox|production")
	}
	tok = strings.ToLower(tok)
	var name *string
	if n, ok := body["name"]; ok && n != nil && n != "" && n != false && n != float64(0) {
		name = nilIfEmpty(text.SafeText(asString(n), 80).Text)
	}
	return a.inTx(ctx, func(t *txn) error {
		// A reinstall or a new login must not leave a stale duplicate delivering elsewhere.
		if _, err := t.Exec(ctx, `UPDATE devices SET apns_token = NULL, apns_env = NULL WHERE apns_token = $1 AND id != $2`, tok, device.ID); err != nil {
			return err
		}
		_, err := t.Exec(ctx, `UPDATE devices SET apns_token = $1, apns_env = $2, name = COALESCE($3, name) WHERE id = $4`, tok, env, name, device.ID)
		return err
	})
}

// RevokeDevice removes one of the user's devices (never the last one).
func (a *Accounts) RevokeDevice(ctx context.Context, user *User, id string) error {
	return a.inTx(ctx, func(t *txn) error {
		// Under the account lock: two devices revoking each other at the same moment must not leave the account with none.
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		var one int
		err := t.QueryRow(ctx, `SELECT 1 FROM devices WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`, id, user.ID).Scan(&one)
		if errors.Is(err, pgx.ErrNoRows) {
			return herr.New(404, "not_found", "no such device")
		}
		if err != nil {
			return err
		}
		left, err := a.store.count(ctx, t, `SELECT COUNT(*) FROM devices WHERE user_id = $1 AND revoked_at IS NULL`, user.ID)
		if err != nil {
			return err
		}
		if left <= 1 {
			return herr.New(409, "last_device", "cannot revoke your only device; delete the account instead")
		}
		if _, err := t.Exec(ctx, `UPDATE devices SET revoked_at = $1, apns_token = NULL WHERE id = $2`, a.now(), id); err != nil {
			return err
		}
		return a.store.Audit(ctx, t, user.ID, "", "device_revoked", "device", map[string]any{"device": id})
	})
}

// MarkUnreachable stops pushing to a token Apple said is dead (410 / BadDeviceToken).
func (a *Accounts) MarkUnreachable(ctx context.Context, apnsToken string) error {
	_, err := a.pool.Exec(ctx, `UPDATE devices SET apns_token = NULL WHERE apns_token = $1`, apnsToken)
	return err
}

// PushTargets are the reachable push targets of one user. Never accepts a target from the client.
func (a *Accounts) PushTargets(ctx context.Context, userID string) ([]*Device, error) {
	rows, err := a.pool.Query(ctx, `SELECT `+deviceCols+` FROM devices WHERE user_id = $1 AND revoked_at IS NULL AND apns_token IS NOT NULL ORDER BY created_at, ord`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Device
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ───────────────────────── account state ─────────────────────────

// SetPaused is the hub-side "approve off": pausing cancels everything queued. One transaction under the account lock (see PauseKey).
func (a *Accounts) SetPaused(ctx context.Context, user *User, paused bool) error {
	return a.inTx(ctx, func(t *txn) error {
		if err := lockUser(ctx, t, user.ID); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `UPDATE users SET paused = $1 WHERE id = $2`, paused, user.ID); err != nil {
			return err
		}
		ev := "resumed"
		if paused {
			ev = "paused"
		}
		if err := a.store.Audit(ctx, t, user.ID, "", ev, "device", nil); err != nil {
			return err
		}
		if !paused {
			return nil
		}
		rows, err := t.Query(ctx, `SELECT id FROM keys WHERE user_id = $1 AND revoked_at IS NULL`, user.ID)
		if err != nil {
			return err
		}
		var keyIDs []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			keyIDs = append(keyIDs, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range keyIDs {
			if err := a.store.cancelAllForKeyTx(ctx, t, id, "key_paused", "system"); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetAnnounce opts in to "every question I can answer is time-sensitive" (Siri reads it out on AirPods; it breaks through Focus).
func (a *Accounts) SetAnnounce(ctx context.Context, user *User, on bool) error {
	if _, err := a.pool.Exec(ctx, `UPDATE users SET announce = $1 WHERE id = $2`, on, user.ID); err != nil {
		return err
	}
	ev := "announce_off"
	if on {
		ev = "announce_on"
	}
	return a.store.Audit(ctx, a.pool, user.ID, "", ev, "device", nil)
}

// AnnounceFor reports the user's announce preference.
func (a *Accounts) AnnounceFor(ctx context.Context, userID string) (bool, error) {
	u, err := a.store.User(ctx, userID)
	if err != nil || u == nil {
		return false, err
	}
	return u.Announce, nil
}

// SetAway turns away mode on or off (optionally for forSec seconds). It only shortens the push grace period; it grants nothing.
func (a *Accounts) SetAway(ctx context.Context, user *User, away bool, forSec int) error {
	var until *int64
	if away && forSec > 0 {
		until = ptr(a.now() + int64(forSec)*1000)
	}
	if _, err := a.pool.Exec(ctx, `UPDATE users SET away = $1, away_until = $2 WHERE id = $3`, away, until, user.ID); err != nil {
		return err
	}
	ev := "away_off"
	if away {
		ev = "away_on"
	}
	return a.store.Audit(ctx, a.pool, user.ID, "", ev, "client", nil)
}

// DeleteUser deletes an account: one DELETE, everything cascades. Waiting agents (on any instance: the wake-up goes out with the
// commit) end their poll and get 404/401 on their next call, then fall back.
func (a *Accounts) DeleteUser(ctx context.Context, user *User) error {
	return a.inTx(ctx, func(t *txn) error {
		rows, err := t.Query(ctx, `SELECT id FROM asks WHERE user_id = $1 AND status = 'pending'`, user.ID)
		if err != nil {
			return err
		}
		var waiting []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			waiting = append(waiting, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID); err != nil {
			return err
		}
		for _, id := range waiting {
			t.wake(id)
		}
		return nil
	})
}

// UserByHubID finds an account by the id a human typed.
func (a *Accounts) UserByHubID(ctx context.Context, input string) (*User, error) {
	id, ok := ids.NormalizeHubID(input)
	if !ok {
		return nil, nil
	}
	u, err := scanUser(a.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE hub_id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// ListUsers returns every account (operator tool).
func (a *Accounts) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := a.pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Usage is an account's current use and its limits.
type Usage struct {
	Pending int         `json:"pending"`
	Asks24h int         `json:"asks_24h"`
	Limits  UsageLimits `json:"limits"`
}

// UsageLimits are the configured per-key and per-account limits.
type UsageLimits struct {
	MaxPendingPerKey  int `json:"max_pending_per_key"`
	MaxPendingPerUser int `json:"max_pending_per_user"`
	RatePerMin        int `json:"rate_per_min"`
	DailyQuota        int `json:"daily_quota"`
}

// Usage reports what an account is using.
func (a *Accounts) Usage(ctx context.Context, user *User) (*Usage, error) {
	pending, err := a.store.count(ctx, a.pool, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND status = 'pending'`, user.ID)
	if err != nil {
		return nil, err
	}
	day, err := a.store.count(ctx, a.pool, `SELECT COUNT(*) FROM asks WHERE user_id = $1 AND created_at > $2`, user.ID, a.now()-86_400_000)
	if err != nil {
		return nil, err
	}
	return &Usage{Pending: pending, Asks24h: day, Limits: UsageLimits{a.cfg.MaxPendingPerKey, a.cfg.MaxPendingPerUsr, a.cfg.RatePerMin, a.cfg.DailyQuota}}, nil
}

func itoa(n int) string { return asString(float64(n)) }
