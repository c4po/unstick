package core

// User is an account. The hub knows nothing else about a person.
type User struct {
	ID         string
	HubID      string
	CreatedAt  int64
	Seq        int64
	Paused     bool
	Away       bool
	AwayUntil  *int64
	Announce   bool
	LastSeenAt *int64
}

// Key is an agent send-key (the secret itself is never stored, only its SHA-256).
type Key struct {
	ID            string
	UserID        string
	Name          string
	Scope         string // ask | notify_only
	Hash          string
	PrevHash      *string
	PrevExpiresAt *int64
	RatePerMin    *int
	DailyQuota    *int
	Paused        bool
	CreatedAt     int64
	LastUsedAt    *int64
	LastUsedIP    *string
	RevokedAt     *int64
}

// Device is a phone or watch credential.
type Device struct {
	ID         string
	UserID     string
	Name       *string
	CredHash   string
	ApnsToken  *string
	ApnsEnv    *string
	CreatedAt  int64
	LastSeenAt *int64
	RevokedAt  *int64
}

const userCols = `id, hub_id, created_at, seq, paused, away, away_until, announce, last_seen_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanUser(r rowScanner) (*User, error) {
	var u User
	if err := r.Scan(&u.ID, &u.HubID, &u.CreatedAt, &u.Seq, &u.Paused, &u.Away, &u.AwayUntil, &u.Announce, &u.LastSeenAt); err != nil {
		return nil, err
	}
	return &u, nil
}

const keyCols = `id, user_id, name, scope, hash, prev_hash, prev_expires_at, rate_per_min, daily_quota, paused, created_at, last_used_at, last_used_ip, revoked_at`

func scanKey(r rowScanner) (*Key, error) {
	var k Key
	if err := r.Scan(&k.ID, &k.UserID, &k.Name, &k.Scope, &k.Hash, &k.PrevHash, &k.PrevExpiresAt, &k.RatePerMin, &k.DailyQuota, &k.Paused,
		&k.CreatedAt, &k.LastUsedAt, &k.LastUsedIP, &k.RevokedAt); err != nil {
		return nil, err
	}
	return &k, nil
}

const deviceCols = `id, user_id, name, cred_hash, apns_token, apns_env, created_at, last_seen_at, revoked_at`

func scanDevice(r rowScanner) (*Device, error) {
	var d Device
	if err := r.Scan(&d.ID, &d.UserID, &d.Name, &d.CredHash, &d.ApnsToken, &d.ApnsEnv, &d.CreatedAt, &d.LastSeenAt, &d.RevokedAt); err != nil {
		return nil, err
	}
	return &d, nil
}
