// Package config reads the hub's settings from the environment. Every setting has a default that is safe on localhost;
// anything that is wrong or half-configured fails at start-up, not at the first request.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// APNs is the Apple push configuration. Nil in Config means no Apple push (asks are only logged).
type APNs struct {
	Key          string // PEM
	KeyID        string
	TeamID       string
	Topic        string
	HostOverride string // an https:// address to use instead of Apple's (a stand-in in tests); certificates are verified as always
}

// Config is the complete runtime configuration.
type Config struct {
	Port        int
	DatabaseURL string
	DBMaxConns  int
	PublicURL   string
	Lang        string // "en" | "zh": the language of the few lines the hub writes itself
	PushContent string // "minimal" | "full"

	DefaultTTLSec    int
	MaxTTLSec        int
	GraceSec         int
	LeaseSec         int
	PollIntervalSec  int
	RemindSec        int
	RatePerMin       int
	DailyQuota       int
	MaxPendingPerKey int
	MaxPendingPerUsr int
	MaxKeysPerUser   int
	MaxWaitersPerUsr int
	AuthFailPerMin   int
	AuthFailPerHub   int

	Registration  string // "open" | "closed"
	RegisterToken string
	// RequireRegisterToken makes an empty RegisterToken a start-up error while sign-up is open. It is off by default (localhost and
	// the tests sign up without a code); a deployment turns it on (HUB_REQUIRE_REGISTER_TOKEN=1) so that a Secret that turned out
	// empty cannot silently leave sign-up open to anyone.
	RequireRegisterToken bool
	RegisterPerHour      int
	TestRequestsPerHour  int

	// TrustedProxyHops is how many reverse proxies in front of the hub append to X-Forwarded-For (0 = none, use the socket address).
	// The client address is the entry that many places from the right: it is the last one a proxy WE run wrote, so
	// everything to its left may be forged by the client.
	TrustedProxyHops int

	LogNotifier bool
	SweepMS     int

	// IdleTimeoutSec is how long the hub keeps an idle client connection open. A load balancer that reuses its connections to the hub
	// closes them after its own idle time, and the hub must never close first (the load balancer would then send a request into a
	// closed connection and answer 502): so it has to be longer than the load balancer's. That is
	// 60 s by default on some load balancers and fixed at 600 s on others: the deployment sets the value (see the chart's overlays).
	IdleTimeoutSec int

	// Retention: how long data is kept after it stopped being useful (0 = keep that kind forever). Defaults are what the hosted
	// service promises in its privacy policy; a self-hosted hub may choose otherwise. See core.RetentionPolicy for what each covers.
	RetentionAskDays     int // resolved asks with their content and answers
	RetentionAuditDays   int // the activity log (no request content)
	RetentionRevokedDays int // revoked agent keys and devices
	RetentionIntervalSec int // how often a pass runs
	// MetricsAddr is where /metrics is served, on its own listener so it is never reachable through the public load balancer
	// (e.g. ":9090"; empty = no metrics endpoint).
	MetricsAddr string
	// DrainSec is how long a shutting-down instance keeps serving after /readyz turned 503, so the load balancer notices and stops
	// sending new connections before any are closed (0 = no wait).
	DrainSec int
	APNs     *APNs
}

// Load reads the configuration through getenv (os.Getenv in production, a map in tests).
func Load(getenv func(string) string) (*Config, error) {
	e := &envReader{get: getenv}
	c := &Config{
		Port:        e.int("PORT", 8080),
		DatabaseURL: firstNonEmpty(getenv("HUB_DATABASE_URL"), getenv("DATABASE_URL")),
		DBMaxConns:  e.int("HUB_DB_MAX_CONNS", 10),
		PublicURL:   strings.TrimSuffix(getenv("HUB_PUBLIC_URL"), "/"),
		Lang:        "zh",
		PushContent: "minimal",

		DefaultTTLSec:    e.int("HUB_DEFAULT_TTL", 300),
		MaxTTLSec:        e.int("HUB_MAX_TTL", 86_400),
		GraceSec:         e.int("HUB_GRACE_SEC", 30),
		LeaseSec:         e.int("HUB_LEASE_SEC", 60),
		PollIntervalSec:  e.int("HUB_POLL_INTERVAL", 5),
		RemindSec:        e.int("HUB_REMIND_SEC", 45),
		RatePerMin:       e.int("HUB_RATE_PER_MIN", 60),
		DailyQuota:       e.int("HUB_DAILY_QUOTA", 2000),
		MaxPendingPerKey: e.int("HUB_MAX_PENDING_PER_KEY", 50),
		MaxPendingPerUsr: e.int("HUB_MAX_PENDING_PER_USER", 200),
		MaxKeysPerUser:   e.int("HUB_MAX_KEYS", 20),
		MaxWaitersPerUsr: e.int("HUB_MAX_WAITERS", 20),
		AuthFailPerMin:   e.int("HUB_AUTH_FAIL_PER_MIN", 60),
		AuthFailPerHub:   e.int("HUB_AUTH_FAIL_PER_HUB", 30),

		Registration:        "open",
		RegisterToken:       getenv("HUB_REGISTER_TOKEN"),
		RegisterPerHour:     e.int("HUB_REGISTER_PER_HOUR", 20),
		TestRequestsPerHour: e.int("HUB_TEST_REQUESTS_PER_HOUR", 30),
		TrustedProxyHops:    e.int("HUB_TRUSTED_PROXY_HOPS", 0),

		LogNotifier: getenv("HUB_LOG_NOTIFIER") == "1",
		SweepMS:     1000,
		MetricsAddr: getenv("HUB_METRICS_ADDR"),
		DrainSec:    e.int("HUB_DRAIN_SEC", 0),

		RequireRegisterToken: getenv("HUB_REQUIRE_REGISTER_TOKEN") == "1",
		IdleTimeoutSec:       e.int("HUB_IDLE_TIMEOUT_SEC", 65),

		RetentionAskDays:     e.int("HUB_RETENTION_ASK_DAYS", 30),
		RetentionAuditDays:   e.int("HUB_RETENTION_AUDIT_DAYS", 90),
		RetentionRevokedDays: e.int("HUB_RETENTION_REVOKED_DAYS", 30),
		RetentionIntervalSec: e.int("HUB_RETENTION_INTERVAL_SEC", 3600),
	}
	if getenv("HUB_LANG") == "en" {
		c.Lang = "en"
	}
	if getenv("HUB_PUSH_CONTENT") == "full" {
		c.PushContent = "full"
	}
	if getenv("HUB_REGISTRATION") == "closed" {
		c.Registration = "closed"
	}
	if e.err != nil {
		return nil, e.err
	}
	if c.MaxTTLSec < 10 || c.GraceSec < 0 || c.LeaseSec < 5 {
		return nil, errors.New("invalid ttl/grace/lease configuration")
	}
	if c.TrustedProxyHops < 0 || c.TrustedProxyHops > 10 {
		return nil, errors.New("HUB_TRUSTED_PROXY_HOPS must be 0..10")
	}
	if c.IdleTimeoutSec < 5 || c.IdleTimeoutSec > 3600 {
		return nil, errors.New("HUB_IDLE_TIMEOUT_SEC must be 5..3600")
	}
	for name, v := range map[string]int{"HUB_RETENTION_ASK_DAYS": c.RetentionAskDays, "HUB_RETENTION_AUDIT_DAYS": c.RetentionAuditDays,
		"HUB_RETENTION_REVOKED_DAYS": c.RetentionRevokedDays} {
		if v < 0 || v > 3650 {
			return nil, fmt.Errorf("%s must be 0 (keep forever) or 1..3650 days", name)
		}
	}
	if c.RetentionIntervalSec < 60 || c.RetentionIntervalSec > 86_400 {
		return nil, errors.New("HUB_RETENTION_INTERVAL_SEC must be 60..86400")
	}
	if c.RequireRegisterToken && c.Registration == "open" && c.RegisterToken == "" {
		return nil, errors.New("HUB_REQUIRE_REGISTER_TOKEN is set and sign-up is open, but HUB_REGISTER_TOKEN is empty: refusing to start with sign-up open to anyone")
	}
	apns, err := loadAPNs(getenv)
	if err != nil {
		return nil, err
	}
	c.APNs = apns
	return c, nil
}

func loadAPNs(getenv func(string) string) (*APNs, error) {
	key, err := readKey(getenv)
	if err != nil {
		return nil, err
	}
	keyID, teamID, topic := getenv("APNS_KEY_ID"), getenv("APNS_TEAM_ID"), getenv("APNS_TOPIC")
	if key == "" && keyID == "" && teamID == "" && topic == "" {
		return nil, nil
	}
	for _, kv := range [][2]string{{"APNS_KEY_ID", keyID}, {"APNS_TEAM_ID", teamID}, {"APNS_TOPIC", topic}} {
		if kv[1] == "" {
			return nil, fmt.Errorf("APNs is partly configured: %s is missing", kv[0])
		}
	}
	if key == "" {
		return nil, errors.New("APNs is partly configured: set APNS_KEY_P8 or APNS_KEY_PATH")
	}
	return &APNs{Key: key, KeyID: keyID, TeamID: teamID, Topic: topic, HostOverride: getenv("APNS_HOST_OVERRIDE")}, nil
}

// readKey accepts the key as PEM or base64(PEM) in APNS_KEY_P8 (multi-line variables are awkward on most platforms),
// or as a file path in APNS_KEY_PATH (a mounted secret).
func readKey(getenv func(string) string) (string, error) {
	if v := strings.TrimSpace(getenv("APNS_KEY_P8")); v != "" {
		if strings.HasPrefix(v, "-----BEGIN") {
			return v, nil
		}
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return "", errors.New("APNS_KEY_P8 is neither a PEM nor base64 of a PEM")
		}
		return string(b), nil
	}
	if p := getenv("APNS_KEY_PATH"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", fmt.Errorf("reading APNS_KEY_PATH: %w", err)
		}
		return string(b), nil
	}
	return "", nil
}

type envReader struct {
	get func(string) string
	err error
}

func (e *envReader) int(name string, dflt int) int {
	v := strings.TrimSpace(e.get(name))
	if v == "" {
		return dflt
	}
	n, err := strconv.Atoi(v)
	if err != nil && e.err == nil {
		e.err = fmt.Errorf("%s must be an integer, got %q", name, v)
	}
	return n
}

func firstNonEmpty(a ...string) string {
	for _, s := range a {
		if s != "" {
			return s
		}
	}
	return ""
}
