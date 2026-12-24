package apns

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/notify"
	"github.com/c4po/unstick/hub/internal/notify/apns/apnstest"
)

// stubDir stands in for the account store.
type stubDir struct {
	mu       sync.Mutex
	devices  []*core.Device
	announce bool
	dead     []string
}

func (d *stubDir) PushTargets(context.Context, string) ([]*core.Device, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]*core.Device(nil), d.devices...), nil
}

func (d *stubDir) MarkUnreachable(_ context.Context, token string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dead = append(d.dead, token)
	return nil
}

func (d *stubDir) AnnounceFor(context.Context, string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.announce, nil
}

func (d *stubDir) deadTokens() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.dead...)
}

const (
	tokenA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tokenB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func device(id, token, env string) *core.Device {
	return &core.Device{ID: id, UserID: "u1", ApnsToken: &token, ApnsEnv: &env}
}

type rig struct {
	t    *testing.T
	fake *apnstest.Fake
	dir  *stubDir
	ch   *Channel
	clk  *clock
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// newRig builds a channel pointed at a fake Apple, with the given extra environment (HUB_LANG, HUB_PUSH_CONTENT) and options.
func newRig(t *testing.T, env map[string]string, opts ...Option) *rig {
	t.Helper()
	fake := apnstest.New(t)
	all := fake.Env()
	for k, v := range env {
		all[k] = v
	}
	cfg, err := config.Load(func(k string) string { return all[k] })
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Unix(1_800_000_000, 0)}
	ch, err := New(cfg, nil, append([]Option{WithRootCAs(fake.RootCAs()), WithClock(clk.now)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ch.Close)
	dir := &stubDir{devices: []*core.Device{device("d1", tokenA, "sandbox")}}
	ch.Bind(dir)
	return &rig{t: t, fake: fake, dir: dir, ch: ch, clk: clk}
}

func viewJSON(t *testing.T, raw string) *core.DeviceView {
	t.Helper()
	var v core.DeviceView
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	return &v
}

const approvalJSON = `{"id":"ask_A9XVNYDFWS6F251G8Z0PR9T4SR","type":"approval","status":"pending","risk":"low","title":"Run the tests",
 "origin":{"key_name":"default"},"action":{"kind":"bash","command":"npm test","cwd":"/srv/app"},"binding_code":"D6",
 "nonce":"vrOtIjJVjesN-LeMjF_xzQ","expires_at":"2027-01-15T08:05:00.000Z"}`

// ───────────────────────── parity with the Node hub ─────────────────────────

// push runs one of the channel's three calls by name.
func (r *rig) push(kind string, v *core.DeviceView) (notify.Result, error) {
	ctx := context.Background()
	switch kind {
	case "request":
		return r.ch.Requested(ctx, v, "u1")
	case "reminder":
		return r.ch.Reminded(ctx, v, "u1")
	}
	return r.ch.Resolved(ctx, v, "u1")
}

func TestWireFormatMatchesTheNodeHub(t *testing.T) {
	b, err := os.ReadFile("testdata/wire_golden.json")
	if err != nil {
		t.Fatalf("golden file missing (%v): the Go channel cannot be checked against the Node one without it", err)
	}
	var cases []struct {
		Name       string          `json:"name"`
		Lang       string          `json:"lang"`
		Content    string          `json:"content"`
		Announce   bool            `json:"announce"`
		Kind       string          `json:"kind"`
		Ask        json.RawMessage `json:"ask"`
		Body       string          `json:"body"`
		CollapseID *string         `json:"collapse_id"`
		Expiration *int64          `json:"expiration"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 50 {
		t.Fatalf("the golden file looks empty (%d cases)", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			env := map[string]string{"HUB_PUSH_CONTENT": c.Content}
			if c.Lang != "" {
				env["HUB_LANG"] = c.Lang
			}
			r := newRig(t, env)
			r.dir.announce = c.Announce
			res, err := r.push(c.Kind, viewJSON(t, string(c.Ask)))
			if err != nil || res.Sent != 1 || res.Failed != 0 {
				t.Fatalf("result %+v, err %v", res, err)
			}
			got := r.fake.Wait(t, 1)[0]
			if got.Raw != c.Body {
				t.Fatalf("body differs from the Node hub's:\n got  %s\n want %s", got.Raw, c.Body)
			}
			if h := got.Header.Get("apns-collapse-id"); c.CollapseID == nil || h != *c.CollapseID {
				t.Errorf("collapse id %q, want %v", h, c.CollapseID)
			}
			exp := got.Header.Get("apns-expiration")
			switch {
			case c.Expiration == nil && exp != "":
				t.Errorf("unexpected apns-expiration %q", exp)
			case c.Expiration != nil && exp != strconv.FormatInt(*c.Expiration, 10):
				t.Errorf("apns-expiration %q, want %d", exp, *c.Expiration)
			}
		})
	}
}

// ───────────────────────── headers ─────────────────────────

func TestHeadersAndRouting(t *testing.T) {
	r := newRig(t, nil)
	r.dir.devices = []*core.Device{device("d1", tokenA, "sandbox")}
	if res, err := r.push("request", viewJSON(t, approvalJSON)); err != nil || res.Sent != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	m := r.fake.Wait(t, 1)[0]
	eq(t, m.Token, tokenA, "device token in the path")
	eq(t, m.Proto, "HTTP/2.0", "protocol")
	eq(t, m.Header.Get("apns-topic"), apnstest.Topic, "topic")
	eq(t, m.Header.Get("apns-push-type"), "alert", "push type")
	eq(t, m.Header.Get("apns-priority"), "10", "priority")
	eq(t, m.Header.Get("apns-collapse-id"), "ask_A9XVNYDFWS6F251G8Z0PR9T4SR", "collapse id")
	eq(t, m.Header.Get("apns-expiration"), "1800000300", "expiration is the ask's own expiry, in seconds")
	eq(t, m.Header.Get("content-type"), "application/json", "content type")
	if !strings.HasPrefix(m.Header.Get("authorization"), "bearer ") || strings.Count(m.JWT, ".") != 2 {
		t.Fatalf("authorization %q", m.Header.Get("authorization"))
	}

	t.Run("a collapse id is cut to the 64 bytes APNs allows", func(t *testing.T) {
		r.fake.Reset()
		v := viewJSON(t, approvalJSON)
		v.ID = strings.Repeat("x", 90)
		if _, err := r.push("request", v); err != nil {
			t.Fatal(err)
		}
		eq(t, r.fake.Wait(t, 1)[0].Header.Get("apns-collapse-id"), strings.Repeat("x", 64), "collapse id")
	})

	t.Run("an ask that has no usable expiry carries no expiration header", func(t *testing.T) {
		r.fake.Reset()
		v := viewJSON(t, approvalJSON)
		v.ExpiresAt = "soon"
		if _, err := r.push("request", v); err != nil {
			t.Fatal(err)
		}
		eq(t, r.fake.Wait(t, 1)[0].Header.Get("apns-expiration"), "", "expiration")
	})

	t.Run("the replacement of a settled ask has the same collapse id and no expiration", func(t *testing.T) {
		r.fake.Reset()
		v := viewJSON(t, approvalJSON)
		v.Status = "answered"
		if _, err := r.push("resolved", v); err != nil {
			t.Fatal(err)
		}
		m := r.fake.Wait(t, 1)[0]
		eq(t, m.Header.Get("apns-collapse-id"), v.ID, "collapse id")
		eq(t, m.Header.Get("apns-expiration"), "", "expiration")
	})
}

func eq[T comparable](t *testing.T, got, want T, what string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

// ───────────────────────── authentication ─────────────────────────

func decodeJWT(t *testing.T, tok string) (head, claims map[string]any, sig []byte, signed string) {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWT: %q", tok)
	}
	dec := func(s string, v *map[string]any) {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("%q is not unpadded base64url: %v", s, err)
		}
		if err := json.Unmarshal(b, v); err != nil {
			t.Fatal(err)
		}
	}
	dec(parts[0], &head)
	dec(parts[1], &claims)
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	return head, claims, sig, parts[0] + "." + parts[1]
}

func TestProviderToken(t *testing.T) {
	r := newRig(t, nil)
	v := viewJSON(t, approvalJSON)
	send := func() string {
		t.Helper()
		before := r.fake.Count()
		if res, err := r.push("request", v); err != nil || res.Sent != 1 {
			t.Fatalf("%+v %v", res, err)
		}
		return r.fake.Wait(t, before+1)[before].JWT
	}

	first := send()
	head, claims, sig, signed := decodeJWT(t, first)
	eq(t, head["alg"], any("ES256"), "alg")
	eq(t, head["kid"], any(apnstest.KeyID), "kid")
	eq(t, claims["iss"], any(apnstest.TeamID), "iss")
	eq(t, claims["iat"], any(float64(1_800_000_000)), "iat")
	if len(sig) != 64 {
		t.Fatalf("the signature is %d bytes: ES256 in a JWT is the 64-byte r||s form, not DER", len(sig))
	}
	sum := sha256.Sum256([]byte(signed))
	if !ecdsa.Verify(r.fake.PublicKey(), sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("the signature does not verify against the key")
	}

	r.clk.advance(44*time.Minute + 59*time.Second)
	eq(t, send(), first, "the token is reused for 45 minutes")
	r.clk.advance(2 * time.Second)
	second := send()
	if second == first {
		t.Fatal("a token older than 45 minutes must be replaced (Apple refuses tokens older than 60)")
	}
	_, claims, _, _ = decodeJWT(t, second)
	eq(t, claims["iat"], any(float64(1_800_000_000+44*60+59+2)), "iat of the new token")
	eq(t, send(), second, "and the new one is reused again")
}

func TestKeyHandling(t *testing.T) {
	cfgWith := func(key string) *config.Config {
		return &config.Config{Lang: "en", PushContent: "minimal", APNs: &config.APNs{Key: key, KeyID: "K", TeamID: "T", Topic: "x"}}
	}
	p256, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	pkcs8 := func(k *ecdsa.PrivateKey) string {
		der, _ := x509.MarshalPKCS8PrivateKey(k)
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	sec1, _ := x509.MarshalECPrivateKey(p256)

	if _, err := New(cfgWith(pkcs8(p256)), nil); err != nil {
		t.Errorf("the .p8 form (PKCS#8): %v", err)
	}
	if _, err := New(cfgWith(string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: sec1}))), nil); err != nil {
		t.Errorf("the SEC 1 form: %v", err)
	}
	for name, key := range map[string]string{
		"not PEM":          "hello",
		"empty":            "",
		"garbage in a PEM": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("nope")})),
		"the wrong curve":  pkcs8(p384),
	} {
		if _, err := New(cfgWith(key), nil); err == nil {
			t.Errorf("%s: a key APNs cannot use must stop the hub at start-up", name)
		}
	}
	if _, err := New(&config.Config{}, nil); err == nil {
		t.Error("without APNs settings there is no channel")
	}
	for host, ok := range map[string]bool{"https://127.0.0.1:8443": true, "https://push.example.test/": true, "http://127.0.0.1:8080": false, "127.0.0.1:8443": false} {
		cfg := cfgWith(pkcs8(p256))
		cfg.APNs.HostOverride = host
		_, err := New(cfg, nil)
		if (err == nil) != ok {
			t.Errorf("host override %q: error %v", host, err)
		}
	}
}

// ───────────────────────── connections ─────────────────────────

func TestOneHTTP2ConnectionIsReusedAndReplacedWhenItDies(t *testing.T) {
	r := newRig(t, nil)
	v := viewJSON(t, approvalJSON)
	push := func() {
		t.Helper()
		if res, err := r.push("request", v); err != nil || res.Sent != 1 {
			t.Fatalf("%+v %v", res, err)
		}
	}
	for range 5 {
		push()
	}
	eq(t, r.fake.Connections(), 1, "five pushes share one connection")
	for _, m := range r.fake.Received() {
		eq(t, m.Proto, "HTTP/2.0", "protocol")
	}

	r.fake.DropConnections()
	push()
	push()
	eq(t, r.fake.Connections(), 2, "a dropped connection is replaced by exactly one new one")
	eq(t, r.fake.Count(), 7, "nothing was lost, nothing was sent twice")
}

func TestPushesToSeveralDevicesGoOutTogether(t *testing.T) {
	r := newRig(t, nil)
	r.dir.devices = []*core.Device{device("d1", tokenA, "sandbox"), device("d2", tokenB, "production")}
	res, err := r.push("request", viewJSON(t, approvalJSON))
	if err != nil || res.Sent != 2 || res.Failed != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	tokens := map[string]bool{}
	for _, m := range r.fake.Wait(t, 2) {
		tokens[m.Token] = true
	}
	if !tokens[tokenA] || !tokens[tokenB] {
		t.Fatalf("both devices must be pushed: %v", tokens)
	}
	// two requests that start together may each dial; once a connection exists they share it
	opened := r.fake.Connections()
	if opened < 1 || opened > 2 {
		t.Fatalf("%d connections for the first two pushes", opened)
	}
	r.fake.Reset()
	if _, err := r.push("request", viewJSON(t, approvalJSON)); err != nil {
		t.Fatal(err)
	}
	r.fake.Wait(t, 2)
	eq(t, r.fake.Connections(), opened, "later pushes open no new connection")
}

func TestTheHostFollowsTheDevicesEnvironment(t *testing.T) {
	cfg := &config.Config{Lang: "en", PushContent: "minimal", APNs: &config.APNs{Key: apnstest.New(t).Env()["APNS_KEY_P8"], KeyID: "K", TeamID: "T", Topic: "x"}}
	ch, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	for env, want := range map[string]string{"production": HostProduction, "sandbox": HostSandbox} {
		got, err := ch.hostFor(device("d", tokenA, env))
		if err != nil || got != want {
			t.Errorf("%s: %q, %v", env, got, err)
		}
	}
	if _, err := ch.hostFor(device("d", tokenA, "staging")); err == nil {
		t.Error("an unknown environment must not be guessed")
	}
	if _, err := ch.hostFor(&core.Device{ID: "d", ApnsToken: ptr(tokenA)}); err == nil {
		t.Error("a device without an environment must not be guessed")
	}
	ch.host = "https://override.test"
	if got, _ := ch.hostFor(device("d", tokenA, "sandbox")); got != "https://override.test" {
		t.Errorf("the override wins: %q", got)
	}
}

func ptr[T any](v T) *T { return &v }

func TestTheCertificateIsVerified(t *testing.T) {
	// Without the test's trust anchor the stand-in's certificate is rejected: there is no way to switch verification off.
	fake := apnstest.New(t)
	cfg, err := config.Load(func(k string) string { return fake.Env()[k] })
	if err != nil {
		t.Fatal(err)
	}
	ch, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	dir := &stubDir{devices: []*core.Device{device("d1", tokenA, "sandbox")}}
	ch.Bind(dir)
	res, err := ch.Requested(context.Background(), viewJSON(t, approvalJSON), "u1")
	if err != nil || res.Sent != 0 || res.Failed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if !strings.Contains(res.Note, "certificate") {
		t.Errorf("the note should say why: %q", res.Note)
	}
	eq(t, fake.Count(), 0, "nothing reached the server")
}

// ───────────────────────── failures never fail the ask ─────────────────────────

func TestRejectionsAreReportedAndDeadTokensAreDropped(t *testing.T) {
	v := viewJSON(t, approvalJSON)
	for _, c := range []struct {
		status int
		reason string
		dead   bool
	}{
		{410, "Unregistered", true},
		{410, "", true},
		{400, "BadDeviceToken", true},
		{400, "DeviceTokenNotForTopic", true},
		{400, "PayloadTooLarge", false},
		{403, "InvalidProviderToken", false},
		{429, "TooManyRequests", false},
		{500, "InternalServerError", false},
		{503, "", false},
	} {
		t.Run(fmt.Sprintf("%d %s", c.status, c.reason), func(t *testing.T) {
			r := newRig(t, nil)
			r.fake.Always(apnstest.Response{Status: c.status, Reason: c.reason})
			res, err := r.push("request", v)
			if err != nil {
				t.Fatalf("a rejection is a result, not an error: %v", err)
			}
			if res.Sent != 0 || res.Failed != 1 {
				t.Fatalf("%+v", res)
			}
			eq(t, res.Note, strings.TrimSpace(fmt.Sprintf("APNs %d %s", c.status, c.reason)), "note")
			dead := r.dir.deadTokens()
			if c.dead {
				eq(t, fmt.Sprint(dead), fmt.Sprint([]string{tokenA}), "tokens marked unreachable")
			} else if len(dead) != 0 {
				t.Fatalf("a token that may still work was dropped: %v", dead)
			}
		})
	}
}

func TestOneDeviceFailingDoesNotStopTheOthers(t *testing.T) {
	r := newRig(t, nil)
	r.dir.devices = []*core.Device{device("d1", tokenA, "sandbox"), device("d2", tokenB, "sandbox")}
	r.fake.Respond(func(token string) apnstest.Response {
		if token == tokenA {
			return apnstest.Response{Status: 410, Reason: "Unregistered"}
		}
		return apnstest.Response{}
	})
	res, err := r.push("request", viewJSON(t, approvalJSON))
	if err != nil || res.Sent != 1 || res.Failed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	eq(t, fmt.Sprint(r.dir.deadTokens()), fmt.Sprint([]string{tokenA}), "only the dead token is dropped")
}

func TestNetworkFailuresAreReportedWithoutTheToken(t *testing.T) {
	r := newRig(t, nil)
	r.fake.Close() // nothing listens any more: connection refused
	var logs strings.Builder
	r.ch.log = slogTo(&logs)
	res, err := r.push("request", viewJSON(t, approvalJSON))
	if err != nil {
		t.Fatalf("a network error is a result, not an error: %v", err)
	}
	if res.Sent != 0 || res.Failed != 1 || res.Note == "" {
		t.Fatalf("%+v", res)
	}
	for what, s := range map[string]string{"the result": res.Note, "the log": logs.String()} {
		if strings.Contains(s, tokenA) {
			t.Errorf("the device token leaked into %s: %s", what, s)
		}
	}
	if logs.Len() == 0 {
		t.Error("the failure should be logged")
	}
}

func TestASlowAppleDoesNotHoldUpThePush(t *testing.T) {
	r := newRig(t, nil, WithRequestTimeout(150*time.Millisecond))
	release := make(chan struct{})
	r.fake.Respond(func(string) apnstest.Response { <-release; return apnstest.Response{} })
	defer close(release)
	start := time.Now()
	res, err := r.push("request", viewJSON(t, approvalJSON))
	if err != nil || res.Failed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("took %v: a request that times out must not be tried over and over", d)
	}
}

func TestACancelledContextStopsThePush(t *testing.T) {
	r := newRig(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := r.ch.Requested(ctx, viewJSON(t, approvalJSON), "u1")
	if err != nil || res.Sent != 0 || res.Failed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	eq(t, r.fake.Count(), 0, "nothing was sent")
}

func TestNoDevicesNoRequests(t *testing.T) {
	r := newRig(t, nil)
	r.dir.devices = nil
	for _, kind := range []string{"request", "reminder", "resolved"} {
		res, err := r.push(kind, viewJSON(t, approvalJSON))
		if err != nil || res.Sent != 0 || res.Failed != 0 || res.Note != "no reachable devices" {
			t.Fatalf("%s: %+v %v", kind, res, err)
		}
	}
	eq(t, r.fake.Count(), 0, "requests")
	if r.ch.Reachable(context.Background(), "u1") {
		t.Fatal("a user without a push token is not reachable")
	}
	r.dir.devices = []*core.Device{device("d1", tokenA, "sandbox")}
	if !r.ch.Reachable(context.Background(), "u1") {
		t.Fatal("a user with a push token is reachable")
	}
}

func TestAChannelThatWasNeverBoundFailsInsteadOfPanicking(t *testing.T) {
	fake := apnstest.New(t)
	cfg, _ := config.Load(func(k string) string { return fake.Env()[k] })
	ch, err := New(cfg, nil, WithRootCAs(fake.RootCAs()))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	if ch.Reachable(context.Background(), "u1") {
		t.Error("unbound: not reachable")
	}
	if _, err := ch.Requested(context.Background(), viewJSON(t, approvalJSON), "u1"); err == nil {
		t.Error("unbound: an error, so the notifier reports it")
	}
}

// ───────────────────────── what the human gets ─────────────────────────

func TestCategoriesAndLevels(t *testing.T) {
	mk := func(typ, risk string) *core.DeviceView {
		v := viewJSON(t, approvalJSON)
		v.Type, v.Risk = typ, risk
		return v
	}
	for _, c := range []struct{ typ, risk, category, level string }{
		{"approval", "low", "APPROVAL", "active"},
		{"approval", "medium", "APPROVAL_UNLOCK", "active"},
		{"approval", "high", "APPROVAL_HIGH", "time-sensitive"},
		{"text", "low", "ASK_TEXT", "active"},
		{"text", "high", "ASK_OPEN", "time-sensitive"},
		{"choice", "low", "ASK_OPEN", "active"},
		{"notify", "low", "ASK_OPEN", "active"},
	} {
		v := mk(c.typ, c.risk)
		eq(t, categoryFor(v), c.category, c.typ+"/"+c.risk+" category")
		eq(t, levelFor(v, false), c.level, c.typ+"/"+c.risk+" level")
	}
	// the announce preference makes everything the human can answer time-sensitive, but not a notice
	for typ, want := range map[string]string{"approval": "time-sensitive", "choice": "time-sensitive", "text": "time-sensitive", "notify": "active"} {
		eq(t, levelFor(mk(typ, "low"), true), want, "announce "+typ)
	}
}

func TestMinimalContentLeaksNothing(t *testing.T) {
	r := newRig(t, nil)
	v := viewJSON(t, approvalJSON)
	secret := "DROP TABLE users"
	v.Title, v.Action.Command, v.Action.Cwd = "drop the production table", `psql -c "`+secret+`"`, "/srv/secret-project"
	k := "acme-deploy-bot"
	v.Origin.KeyName = &k
	th := "session-42"
	v.Thread = &th
	for _, kind := range []string{"request", "reminder"} {
		r.fake.Reset()
		if _, err := r.push(kind, v); err != nil {
			t.Fatal(err)
		}
		wire := r.fake.Wait(t, 1)[0].Raw
		for _, s := range []string{"DROP TABLE", "production", "secret-project", "psql", "acme", "session-42", "thread-id"} {
			if strings.Contains(wire, s) {
				t.Errorf("%s: %q went through Apple: %s", kind, s, wire)
			}
		}
	}
	r.fake.Reset()
	v.Status = "answered"
	v.Answer = &model.Answer{Action: "accept"}
	if _, err := r.push("resolved", v); err != nil {
		t.Fatal(err)
	}
	wire := r.fake.Wait(t, 1)[0].Raw
	for _, s := range []string{"drop the", "acme", "session-42", "thread-id", `"body"`} {
		if strings.Contains(wire, s) {
			t.Errorf("resolved: %q went through Apple: %s", s, wire)
		}
	}
}

func TestFullContentCarriesTheText(t *testing.T) {
	r := newRig(t, map[string]string{"HUB_PUSH_CONTENT": "full", "HUB_LANG": "en"})
	v := viewJSON(t, approvalJSON)
	if _, err := r.push("request", v); err != nil {
		t.Fatal(err)
	}
	var p struct {
		APS struct {
			Alert struct{ Title, Subtitle, Body string }
			Sound string
		}
	}
	if err := json.Unmarshal([]byte(r.fake.Wait(t, 1)[0].Raw), &p); err != nil {
		t.Fatal(err)
	}
	eq(t, p.APS.Alert.Title, "Run the tests", "title")
	eq(t, p.APS.Alert.Subtitle, "default · Low risk  #D6", "subtitle")
	eq(t, p.APS.Alert.Body, "npm test\nin app", "body")
	eq(t, p.APS.Sound, "default", "sound")
}

func TestARoundTripThroughTheWireIsPlainJSON(t *testing.T) {
	// text with characters JSON encoders like to escape goes out as it is
	r := newRig(t, map[string]string{"HUB_PUSH_CONTENT": "full"})
	v := viewJSON(t, approvalJSON)
	v.Title = `a <b> & "c" 你好`
	if _, err := r.push("request", v); err != nil {
		t.Fatal(err)
	}
	m := r.fake.Wait(t, 1)[0]
	if !strings.Contains(m.Raw, `"title":"a <b> \u0026`) && !strings.Contains(m.Raw, `"title":"a <b> & \"c\" 你好"`) {
		t.Fatalf("unexpected encoding: %s", m.Raw)
	}
	alert := m.Payload["aps"].(map[string]any)["alert"].(map[string]any)
	eq(t, alert["title"], any(`a <b> & "c" 你好`), "title survives")
}

func slogTo(w *strings.Builder) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }
