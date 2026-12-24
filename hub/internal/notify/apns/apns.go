// Package apns is the Apple push channel: a direct HTTP/2 client for the APNs provider API with token-based authentication
// (an ES256 JWT signed with the .p8 key). Standard library only. It is a port of server/src/notify/apns.mjs.
//
// Push targets always come from the DATABASE, per user, never from a request (F7). The notification categories the iOS app
// registers are:
//
//	APPROVAL / APPROVAL_UNLOCK / APPROVAL_HIGH  approve + deny (UNLOCK: approving needs the phone unlocked; HIGH: deny only)
//	ASK_TEXT                                    a text-input action (type or dictate the answer on the notification)
//	ASK_OPEN                                    "open to answer" for choices and notices (a choice with 2-3 options gets buttons from the app's extension)
//
// A resolved ask is pushed again with the SAME apns-collapse-id, which makes iOS (and the paired Watch) replace the old alert in
// place instead of leaving it behind. The default push content is MINIMAL (see minimalRequest): Apple sees an ask id and a generic
// line, never the command. HUB_PUSH_CONTENT=full puts the text in the push itself.
package apns

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/notify"
	"github.com/c4po/unstick/hub/internal/render"
)

// The two APNs endpoints; a device registers for one of them with apns_env.
const (
	HostProduction = "https://api.push.apple.com"
	HostSandbox    = "https://api.sandbox.push.apple.com"
)

// jwtLifetime: Apple rejects tokens older than 60 minutes and throttles refreshes that come faster than every 20, so one token
// is reused for 45.
const jwtLifetime = 45 * 60

// requestTimeout bounds one push to one device (the notifier bounds the whole fan-out at 4 seconds as well).
const requestTimeout = 10 * time.Second

// deadReasons are the rejections that mean the token will never work again, besides HTTP 410.
var deadReasons = map[string]bool{"Unregistered": true, "BadDeviceToken": true, "DeviceTokenNotForTopic": true}

// Directory is what the channel needs from the account store; *core.Accounts implements it.
type Directory interface {
	PushTargets(ctx context.Context, userID string) ([]*core.Device, error)
	MarkUnreachable(ctx context.Context, apnsToken string) error
	AnnounceFor(ctx context.Context, userID string) (bool, error)
}

// Channel sends Apple pushes. It implements notify.Channel.
type Channel struct {
	key     *ecdsa.PrivateKey
	keyID   string
	teamID  string
	topic   string
	host    string // overrides the per-device host when not empty
	lang    string
	content string // "minimal" | "full"
	log     *slog.Logger
	now     func() time.Time
	timeout time.Duration
	client  *http.Client
	tr      *http.Transport

	mu  sync.Mutex
	dir Directory
	jwt struct {
		token string
		iat   int64
	}
}

var _ notify.Channel = (*Channel)(nil)

// Option tunes New. The options exist for tests: production code passes none.
type Option func(*Channel)

// WithRootCAs makes the channel trust these roots INSTEAD of the system's (a test stand-in for Apple serves its own certificate).
// There is deliberately no environment switch for this: a production hub always verifies Apple's certificate.
func WithRootCAs(pool *x509.CertPool) Option {
	return func(c *Channel) { c.tr.TLSClientConfig.RootCAs = pool }
}

// WithClock replaces the clock the JWT's issue time is read from.
func WithClock(now func() time.Time) Option { return func(c *Channel) { c.now = now } }

// WithRequestTimeout replaces the per-device time limit (10 s).
func WithRequestTimeout(d time.Duration) Option { return func(c *Channel) { c.timeout = d } }

// New builds the channel from the configuration (cfg.APNs must be set; cfg.Lang and cfg.PushContent are used too). It fails when the
// key cannot be used, so a bad key stops the hub at start-up, not at the first push. Bind must be called before the hub starts.
func New(cfg *config.Config, log *slog.Logger, opts ...Option) (*Channel, error) {
	if cfg.APNs == nil {
		return nil, errors.New("apns: not configured")
	}
	key, err := parseKey(cfg.APNs.Key)
	if err != nil {
		return nil, err
	}
	if h := cfg.APNs.HostOverride; h != "" && !strings.HasPrefix(h, "https://") {
		// The override exists to point the hub at a stand-in for Apple; it must not be a way to send the provider token in clear.
		return nil, errors.New("apns: APNS_HOST_OVERRIDE must be an https:// address")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	tr := &http.Transport{
		ForceAttemptHTTP2:   true, // required once a TLS config is set; APNs speaks nothing else
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext:         (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 5 * time.Second,
		// Apple wants connections kept open, not reopened per push; the transport redials when one dies, and the pings find
		// a connection that went away silently (a NAT that dropped it) before a push has to.
		IdleConnTimeout: time.Hour,
		HTTP2:           &http.HTTP2Config{SendPingTimeout: 30 * time.Second, PingTimeout: 15 * time.Second},
	}
	c := &Channel{
		key: key, keyID: cfg.APNs.KeyID, teamID: cfg.APNs.TeamID, topic: cfg.APNs.Topic,
		host: strings.TrimSuffix(cfg.APNs.HostOverride, "/"), lang: cfg.Lang, content: cfg.PushContent,
		log: log, now: time.Now, timeout: requestTimeout, tr: tr, client: &http.Client{Transport: tr},
	}
	for _, o := range opts {
		o(c)
	}
	return c, nil
}

// parseKey reads the .p8 file (PKCS#8 PEM; the SEC 1 form is accepted too). APNs needs a P-256 key.
func parseKey(pemText string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		return nil, errors.New("apns: the key is not PEM")
	}
	var key *ecdsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok {
			return nil, errors.New("apns: the key is not an EC key")
		}
		key = ec
	} else if ec, err2 := x509.ParseECPrivateKey(block.Bytes); err2 == nil {
		key = ec
	} else {
		return nil, errors.New("apns: cannot read the key (expected the PKCS#8 .p8 file from Apple)")
	}
	if key.Curve != elliptic.P256() {
		return nil, errors.New("apns: the key must be a P-256 key (ES256)")
	}
	return key, nil
}

// Bind gives the channel its account store. The hub creates the store inside hub.New, after the channels were built, so this is
// called once between hub.New and Start.
func (c *Channel) Bind(d Directory) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dir = d
}

func (c *Channel) directory() (Directory, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dir == nil {
		return nil, errors.New("apns channel is not bound to the account store")
	}
	return c.dir, nil
}

func (*Channel) Name() string { return "apns" }

// Close drops the idle connections.
func (c *Channel) Close() { c.tr.CloseIdleConnections() }

// Reachable: the user has at least one device that registered a push token.
func (c *Channel) Reachable(ctx context.Context, userID string) bool {
	d, err := c.directory()
	if err != nil {
		return false
	}
	targets, err := d.PushTargets(ctx, userID)
	if err != nil {
		c.log.Warn("apns reachable check failed", "error", err.Error())
		return false
	}
	return len(targets) > 0
}

// ───────────────────────── authentication ─────────────────────────

func b64u(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// token returns the provider JWT: ES256 over "header.claims", the signature in the IEEE P1363 form (r || s, 64 bytes), cached for 45 minutes.
func (c *Channel) token() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	iat := c.now().Unix()
	if c.jwt.token != "" && iat-c.jwt.iat < jwtLifetime {
		return c.jwt.token, nil
	}
	head, _ := json.Marshal(struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}{"ES256", c.keyID})
	claims, _ := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}{c.teamID, iat})
	signing := b64u(head) + "." + b64u(claims)
	sum := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, c.key, sum[:])
	if err != nil {
		return "", fmt.Errorf("signing the provider token: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	c.jwt.token, c.jwt.iat = signing+"."+b64u(sig), iat
	return c.jwt.token, nil
}

// ───────────────────────── categories and levels ─────────────────────────

// categoryFor is the category the notification should end up with: which buttons the human gets.
func categoryFor(v *core.DeviceView) string {
	// A free-text question can be answered right on the notification (dictation on the Watch/AirPods-paired phone), unless it is high risk.
	if v.Type == "text" {
		if v.Risk == "high" {
			return "ASK_OPEN"
		}
		return "ASK_TEXT"
	}
	if v.Type != "approval" {
		return "ASK_OPEN"
	}
	// low: one-tap approve/deny anywhere (lock screen, Watch); medium: approving needs the phone unlocked (auth floor "unlock");
	// high: Deny only (always safe); approving means opening the app (Face ID there). The app registers all four categories.
	switch v.Risk {
	case "high":
		return "APPROVAL_HIGH"
	case "medium":
		return "APPROVAL_UNLOCK"
	}
	return "APPROVAL"
}

// levelFor: only high-risk asks may break through Focus on their own. A human who wants to hear every question through AirPods
// (Siri announces time-sensitive notifications) can opt in; then everything they can answer is time-sensitive.
func levelFor(v *core.DeviceView, announce bool) string {
	if v.Risk == "high" || (announce && (v.Type == "approval" || v.Type == "choice" || v.Type == "text")) {
		return "time-sensitive"
	}
	return "active"
}

func relevance(v *core.DeviceView) float64 {
	if v.Risk == "high" {
		return 1
	}
	return 0.7
}

// ───────────────────────── payloads ─────────────────────────

type alertJSON struct {
	Title    string  `json:"title"`
	Subtitle *string `json:"subtitle,omitempty"`
	Body     *string `json:"body,omitempty"`
}

type apsJSON struct {
	Alert             alertJSON `json:"alert"`
	Sound             string    `json:"sound,omitempty"`
	Category          string    `json:"category,omitempty"`
	ThreadID          *string   `json:"thread-id,omitempty"`
	MutableContent    int       `json:"mutable-content,omitempty"`
	InterruptionLevel string    `json:"interruption-level"`
	RelevanceScore    float64   `json:"relevance-score,omitempty"`
}

type requestHub struct {
	V         int    `json:"v"`
	ID        string `json:"id"`
	Type      string `json:"type"`
	Nonce     string `json:"nonce,omitempty"`
	Risk      string `json:"risk"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
	Min       bool   `json:"min,omitempty"`
	Category  string `json:"category,omitempty"`
	Reminder  bool   `json:"reminder,omitempty"`
}

type resolvedHub struct {
	V            int     `json:"v"`
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	StatusReason *string `json:"status_reason"`
	Resolved     bool    `json:"resolved"`
}

type payload struct {
	APS apsJSON `json:"aps"`
	Hub any     `json:"hub"`
}

func sp(s string) *string { return &s }

// threadID is what groups the notifications of one conversation on the phone: the agent's own thread, else the key's name.
func threadID(v *core.DeviceView) *string {
	switch {
	case v.Thread != nil:
		return v.Thread
	case v.Origin.KeyName != nil:
		return v.Origin.KeyName
	}
	return sp("asks")
}

// minimalRequest: Apple (and a relay) see an ask id and a generic line, never the command. The alert is generic and its category is
// OPEN-ONLY: the app's notification extension fetches the real text from the hub and only then upgrades the category to
// `hub.category`. If the extension cannot (no network, killed), the human gets a harmless "open to view" notification instead of
// an Approve button on something they cannot see.
func (c *Channel) minimalRequest(v *core.DeviceView, reminder, announce bool) payload {
	t := render.StringsFor(c.lang)
	body := t.PendingBody
	if reminder {
		body = t.Reminder
	}
	p := payload{
		APS: apsJSON{
			Alert:             alertJSON{Title: t.PendingTitle, Body: &body},
			Category:          "ASK_OPEN",
			MutableContent:    1,
			InterruptionLevel: levelFor(v, announce),
			RelevanceScore:    relevance(v),
		},
		Hub: requestHub{
			V: 1, ID: v.ID, Type: v.Type, Nonce: v.Nonce, Risk: v.Risk, Code: v.BindingCode, ExpiresAt: v.ExpiresAt,
			Min: true, Category: categoryFor(v), Reminder: reminder,
		},
	}
	if !reminder {
		p.APS.Sound = "default"
	}
	return p
}

func (c *Channel) requestPayload(v *core.DeviceView, reminder, announce bool) payload {
	if c.content == "minimal" {
		return c.minimalRequest(v, reminder, announce)
	}
	a := render.Alert(v, c.lang, reminder)
	p := payload{
		APS: apsJSON{
			Alert:             alertJSON{Title: a.Title, Subtitle: &a.Subtitle, Body: &a.Body},
			Category:          categoryFor(v),
			ThreadID:          threadID(v),
			InterruptionLevel: levelFor(v, announce),
			RelevanceScore:    relevance(v),
		},
		Hub: requestHub{V: 1, ID: v.ID, Type: v.Type, Nonce: v.Nonce, Risk: v.Risk, Code: v.BindingCode, ExpiresAt: v.ExpiresAt},
	}
	if !reminder {
		p.APS.Sound = "default"
	}
	return p
}

// ───────────────────────── the notify.Channel methods ─────────────────────────

func (c *Channel) Requested(ctx context.Context, v *core.DeviceView, userID string) (notify.Result, error) {
	return c.request(ctx, v, userID, false)
}

func (c *Channel) Reminded(ctx context.Context, v *core.DeviceView, userID string) (notify.Result, error) {
	return c.request(ctx, v, userID, true)
}

func (c *Channel) request(ctx context.Context, v *core.DeviceView, userID string, reminder bool) (notify.Result, error) {
	dir, err := c.directory()
	if err != nil {
		return notify.Result{}, err
	}
	devices, err := dir.PushTargets(ctx, userID)
	if err != nil {
		return notify.Result{}, err
	}
	if len(devices) == 0 {
		return notify.Result{Note: "no reachable devices"}, nil
	}
	announce, err := dir.AnnounceFor(ctx, userID)
	if err != nil {
		c.log.Warn("apns: announce preference unavailable, using the default", "error", err.Error())
	}
	opts := sendOpts{collapseID: v.ID}
	if t, err := time.Parse(time.RFC3339Nano, v.ExpiresAt); err == nil && t.Unix() > 0 {
		opts.expiresAt = t.Unix()
	}
	return c.fanout(ctx, dir, devices, c.requestPayload(v, reminder, announce), opts), nil
}

// Resolved replaces the alert of a settled ask in place: the SAME collapse id, passive, no sound.
func (c *Channel) Resolved(ctx context.Context, v *core.DeviceView, userID string) (notify.Result, error) {
	dir, err := c.directory()
	if err != nil {
		return notify.Result{}, err
	}
	devices, err := dir.PushTargets(ctx, userID)
	if err != nil {
		return notify.Result{}, err
	}
	if len(devices) == 0 {
		return notify.Result{Note: "no reachable devices"}, nil
	}
	r := render.Resolved(v, c.lang)
	p := payload{
		APS: apsJSON{
			Alert: alertJSON{Title: r.Title}, // minimal: the outcome line only, not who asked and not what about
			// A quiet replacement of the original alert: no sound, it does not light up the screen.
			InterruptionLevel: "passive",
		},
		Hub: resolvedHub{V: 1, ID: v.ID, Status: v.Status, StatusReason: v.StatusReason, Resolved: true},
	}
	if c.content != "minimal" {
		p.APS.Alert.Body = &r.Body
		p.APS.ThreadID = threadID(v)
	}
	return c.fanout(ctx, dir, devices, p, sendOpts{collapseID: v.ID}), nil
}

// ───────────────────────── sending ─────────────────────────

type sendOpts struct {
	collapseID string
	expiresAt  int64 // unix seconds; 0 = none
}

type outcome struct {
	sent bool
	note string // why not, when not
}

// fanout pushes one payload to every device, all at once. An APNs rejection or a network error is reported in the Result and
// never fails the ask.
func (c *Channel) fanout(ctx context.Context, dir Directory, devices []*core.Device, p payload, o sendOpts) notify.Result {
	body, err := marshal(p)
	if err != nil {
		return notify.Result{Failed: len(devices), Note: "cannot encode the payload"}
	}
	out := make([]outcome, len(devices))
	var wg sync.WaitGroup
	for i, d := range devices {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = c.sendTo(ctx, dir, d, body, o)
		}()
	}
	wg.Wait()
	var res notify.Result
	for _, r := range out {
		if r.sent {
			res.Sent++
			continue
		}
		res.Failed++
		if res.Note == "" {
			res.Note = r.note
		}
	}
	return res
}

func marshal(p payload) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

func (c *Channel) hostFor(d *core.Device) (string, error) {
	if c.host != "" {
		return c.host, nil
	}
	env := ""
	if d.ApnsEnv != nil {
		env = *d.ApnsEnv
	}
	switch env {
	case "production":
		return HostProduction, nil
	case "sandbox":
		return HostSandbox, nil
	}
	return "", fmt.Errorf("device has no valid apns_env (%q)", env)
}

func (c *Channel) sendTo(ctx context.Context, dir Directory, d *core.Device, body []byte, o sendOpts) outcome {
	if d.ApnsToken == nil || *d.ApnsToken == "" {
		return outcome{note: "device has no push token"}
	}
	token := *d.ApnsToken
	host, err := c.hostFor(d)
	if err != nil {
		c.log.Warn("apns error", "error", err.Error(), "device", d.ID)
		return outcome{note: err.Error()}
	}
	status, reason, err := c.post(ctx, host, token, body, o)
	if err != nil {
		c.log.Warn("apns error", "error", err.Error(), "device", d.ID)
		return outcome{note: err.Error()}
	}
	if status == http.StatusOK {
		return outcome{sent: true}
	}
	c.log.Warn("apns reject", "status", status, "reason", reason, "device", d.ID)
	if status == http.StatusGone || deadReasons[reason] { // F9: stop pushing to a token that will never work again
		mctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := dir.MarkUnreachable(mctx, token); err != nil {
			c.log.Warn("apns: could not mark a dead token unreachable", "error", err.Error(), "device", d.ID)
		}
	}
	return outcome{note: strings.TrimSpace("APNs " + strconv.Itoa(status) + " " + reason)}
}

// post sends one notification. A transport failure is tried once more: the connection may have died while it sat idle (the
// transport then dials a new one), and a repeat of the same push with the same collapse id replaces itself.
func (c *Channel) post(ctx context.Context, host, token string, body []byte, o sendOpts) (status int, reason string, err error) {
	for attempt := 0; ; attempt++ {
		status, reason, err = c.postOnce(ctx, host, token, body, o)
		if err == nil || attempt == 1 || ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return status, reason, err
		}
	}
}

func (c *Channel) postOnce(ctx context.Context, host, token string, body []byte, o sendOpts) (int, string, error) {
	jwt, err := c.token()
	if err != nil {
		return 0, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, host+"/3/device/"+url.PathEscape(token), bytes.NewReader(body))
	if err != nil {
		return 0, "", scrub(err)
	}
	h := req.Header
	h.Set("Authorization", "bearer "+jwt)
	h.Set("Apns-Topic", c.topic)
	h.Set("Apns-Push-Type", "alert")
	h.Set("Apns-Priority", "10")
	if o.collapseID != "" {
		id := o.collapseID
		if len(id) > 64 { // APNs allows 64 bytes
			id = id[:64]
		}
		h.Set("Apns-Collapse-Id", id)
	}
	if o.expiresAt > 0 {
		h.Set("Apns-Expiration", strconv.FormatInt(o.expiresAt, 10))
	}
	h.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, "", scrub(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_, _ = io.Copy(io.Discard, resp.Body) // let the connection be reused
	var rj struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &rj)
	return resp.StatusCode, rj.Reason, nil
}

// scrub removes the request URL from a transport error: it contains the device token, which must not reach logs or API answers.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
