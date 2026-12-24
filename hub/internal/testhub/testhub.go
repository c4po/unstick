// Package testhub boots a complete hub for tests: a private Postgres schema per test, a clock the test moves by hand, a recording
// push channel and an HTTP server on a random port. It mirrors server/test/helpers.mjs of the Node hub.
package testhub

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/clock"
	"github.com/c4po/unstick/hub/internal/config"
	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/httpapi"
	"github.com/c4po/unstick/hub/internal/hub"
	"github.com/c4po/unstick/hub/internal/notify"
	"github.com/c4po/unstick/hub/internal/notify/apns"
	"github.com/c4po/unstick/hub/internal/notify/apns/apnstest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultURL is the local development database (see hub/scripts/dev-db.sh); CI sets UNSTICK_TEST_DATABASE_URL.
const DefaultURL = "postgres://unstick@127.0.0.1:54017/unstick_test?sslmode=disable"

// StartTime is where every test clock starts.
const StartTime = int64(1_800_000_000_000)

// M is a JSON object.
type M = map[string]any

type absent struct{}

// Absent, as a value in a patch, removes the key (what `undefined` did in the Node tests).
var Absent = absent{}

// Merge returns base with patch applied; Absent values delete keys.
func Merge(base, patch M) M {
	out := M{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if _, del := v.(absent); del {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

// Recording is a push channel that records what the hub asked of it.
type Recording struct {
	mu       sync.Mutex
	Silent   bool // records, but reports nothing sent (so real channels' counts stand alone)
	Fail     bool
	reach    map[string]bool
	calls    []Call
	ChanName string
	gate     chan struct{}
	blocked  int
}

// Call is one recorded channel call.
type Call struct {
	Method string
	ID     string
	UserID string
	View   core.DeviceView
	CtxErr error // the context's error when the call was made (a delivery must not be cut short)
}

// NewRecording makes an empty recorder.
func NewRecording() *Recording { return &Recording{reach: map[string]bool{}, ChanName: "rec"} }

func (r *Recording) Name() string { return r.ChanName }
func (r *Recording) Close()       {}

// SetFail makes every following channel call fail (or stops doing so); safe while background deliveries are running.
func (r *Recording) SetFail(on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Fail = on
}

// SetReachable marks a user as reachable (or not) for require_delivery.
func (r *Recording) SetReachable(userID string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reach[userID] = ok
}

func (r *Recording) Reachable(_ context.Context, userID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reach[userID]
}

// SetGate holds every channel call until ch is closed (nil removes the gate): a delivery that is in flight while the test does something else.
func (r *Recording) SetGate(ch chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gate = ch
}

// Blocked is how many channel calls are waiting at the gate.
func (r *Recording) Blocked() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.blocked
}

func (r *Recording) rec(ctx context.Context, method string, v *core.DeviceView, userID string) (notify.Result, error) {
	r.mu.Lock()
	gate := r.gate
	if gate != nil {
		r.blocked++
	}
	r.mu.Unlock()
	if gate != nil {
		<-gate
		r.mu.Lock()
		r.blocked--
		r.mu.Unlock()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Fail {
		return notify.Result{}, fmt.Errorf("channel down")
	}
	r.calls = append(r.calls, Call{Method: method, ID: v.ID, UserID: userID, View: *v, CtxErr: ctx.Err()})
	if r.Silent {
		return notify.Result{}, nil
	}
	return notify.Result{Sent: 1}, nil
}

func (r *Recording) Requested(ctx context.Context, v *core.DeviceView, u string) (notify.Result, error) {
	return r.rec(ctx, "requested", v, u)
}
func (r *Recording) Reminded(ctx context.Context, v *core.DeviceView, u string) (notify.Result, error) {
	return r.rec(ctx, "reminded", v, u)
}
func (r *Recording) Resolved(ctx context.Context, v *core.DeviceView, u string) (notify.Result, error) {
	return r.rec(ctx, "resolved", v, u)
}

// Of returns the recorded calls of a method, optionally only for one ask.
func (r *Recording) Of(method, id string) []Call {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Call
	for _, c := range r.calls {
		if c.Method == method && (id == "" || c.ID == id) {
			out = append(out, c)
		}
	}
	return out
}

// Env is one running hub.
type Env struct {
	T      *testing.T
	Clock  *clock.Fake
	Cfg    *config.Config
	Hub    *hub.Hub
	Pool   *pgxpool.Pool
	Chan   *Recording
	Apple  *apnstest.Fake // the stand-in for Apple's servers when Options.APNs was set
	Server *httptest.Server
	Base   string
	logs   *logSink
	schema string
	opts   Options
	stop   sync.Once
}

type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// Logs returns everything the hub logged so far.
func (e *Env) Logs() string {
	e.logs.mu.Lock()
	defer e.logs.mu.Unlock()
	return e.logs.buf.String()
}

// Options tune Start.
type Options struct {
	Env      map[string]string // configuration variables, like the real environment
	RealTime bool              // use the wall clock and let the hub sweep itself (processes talking to the hub over the network)
	Channel  *Recording
	// APNs runs the REAL Apple push channel against this stand-in for Apple, next to the recording channel (make that one
	// Silent to let the Apple channel's counts stand alone). Its settings join Env, so the hub reads them like in production.
	APNs *apnstest.Fake
	// Reuse boots the hub over the database (and the clock) of an earlier Env that has been shut down: a process restart. Prefer Env.Restart.
	Reuse *Env
}

// DatabaseURL is the Postgres the tests use.
func DatabaseURL() string {
	if u := os.Getenv("UNSTICK_TEST_DATABASE_URL"); u != "" {
		return u
	}
	return DefaultURL
}

// Start boots a hub. The test is skipped when no database is reachable and the run is not in CI.
func Start(t *testing.T, opts ...Options) *Env {
	t.Helper()
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	ctx := context.Background()
	url := DatabaseURL()
	admin, err := pgxpool.New(ctx, url)
	if err == nil {
		err = admin.Ping(ctx)
	}
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("test database not reachable: %v", err)
		}
		t.Skipf("no test database (%s): %v", url, err)
	}
	owner := o.Reuse == nil // the Env that created the schema drops it
	var schema string
	if owner {
		var b [6]byte
		_, _ = rand.Read(b[:])
		schema = "t_" + hex.EncodeToString(b[:])
		if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
	} else {
		schema = o.Reuse.schema
	}
	env := map[string]string{"HUB_DATABASE_URL": url}
	if o.APNs != nil {
		for k, v := range o.APNs.Env() {
			env[k] = v
		}
	}
	for k, v := range o.Env {
		env[k] = v
	}
	cfg, err := config.Load(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if o.RealTime {
		cfg.SweepMS = 100
	} else {
		cfg.SweepMS = 0 // the test drives Tick by hand
	}
	pool, err := core.Open(ctx, url, 8, schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := core.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var clk clock.Clock = clock.NewFake(StartTime)
	fake, _ := clk.(*clock.Fake)
	if o.Reuse != nil && o.Reuse.Clock != nil {
		clk, fake = o.Reuse.Clock, o.Reuse.Clock
	}
	if o.RealTime {
		clk, fake = clock.System{}, nil
	}
	rec := o.Channel
	if rec == nil {
		rec = NewRecording()
	}
	sink := &logSink{}
	log := slog.New(slog.NewJSONHandler(sink, nil))
	channels := []notify.Channel{rec}
	var apple *apns.Channel
	if o.APNs != nil {
		apple, err = apns.New(cfg, log, apns.WithRootCAs(o.APNs.RootCAs()), apns.WithClock(func() time.Time { return time.UnixMilli(clk.NowMS()) }))
		if err != nil {
			t.Fatal(err)
		}
		channels = append(channels, apple)
	}
	h := hub.New(cfg, pool, clk, log, nil, channels...)
	if apple != nil {
		apple.Bind(h.Accounts)
	}
	api := httpapi.New(h) // before Start: it registers the scheduler's tick hooks
	if err := h.Start(ctx); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api)
	e := &Env{T: t, Clock: fake, Cfg: cfg, Hub: h, Pool: pool, Chan: rec, Apple: o.APNs, Server: srv, Base: srv.URL, logs: sink, schema: schema, opts: o}
	t.Cleanup(func() {
		e.Shutdown()
		if owner {
			_, _ = admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		}
		admin.Close()
	})
	return e
}

// Shutdown stops the hub, its HTTP server and its database pool (the schema and the data stay). Safe to call more than once;
// the test's cleanup calls it too.
func (e *Env) Shutdown() {
	e.stop.Do(func() {
		e.Server.CloseClientConnections()
		e.Hub.Stop()
		e.Server.Close()
		e.Pool.Close()
	})
}

// Restart is a process restart: this hub stops, and a new one (new pool, new recording channel, empty in-memory state) starts over the
// same database and the same clock. Use the returned Env from then on.
func (e *Env) Restart() *Env {
	e.T.Helper()
	e.Shutdown()
	o := Options{Env: e.opts.Env, RealTime: e.opts.RealTime, APNs: e.opts.APNs, Reuse: e}
	return Start(e.T, o)
}

// Peer boots a SECOND hub instance over the same database and clock while this one keeps running: two replicas behind one load
// balancer. Each has its own HTTP server, scheduler, listener and recording channel; use Tenant.On(peer) to talk to it.
func (e *Env) Peer() *Env {
	e.T.Helper()
	return Start(e.T, Options{Env: e.opts.Env, RealTime: e.opts.RealTime, APNs: e.opts.APNs, Reuse: e})
}

// Advance moves the test clock.
func (e *Env) Advance(d time.Duration) { e.Clock.Advance(d) }

// Tick runs one scheduler step.
func (e *Env) Tick() {
	e.T.Helper()
	if err := e.Hub.Tick(context.Background()); err != nil {
		e.T.Fatalf("tick: %v", err)
	}
}

// Agent holds the credentials an agent presents.
type Agent struct{ HubID, Key string }

// Req describes one API call.
type Req struct {
	Agent   *Agent
	Device  string
	Body    any    // marshalled as JSON
	RawBody string // sent as is (when not empty)
	Headers map[string]string
}

// Resp is the answer to one API call.
type Resp struct {
	Status int
	Body   any // decoded JSON (nil for an empty body)
	Text   string
	Header http.Header
}

// API performs a call against the hub's HTTP server.
func (e *Env) API(method, path string, req ...Req) Resp {
	e.T.Helper()
	var r Req
	if len(req) > 0 {
		r = req[0]
	}
	var body io.Reader
	switch {
	case r.RawBody != "":
		body = strings.NewReader(r.RawBody)
	case r.Body != nil:
		b, err := json.Marshal(r.Body)
		if err != nil {
			e.T.Fatal(err)
		}
		body = bytes.NewReader(b)
	}
	hr, err := http.NewRequest(method, e.Base+path, body)
	if err != nil {
		e.T.Fatal(err)
	}
	switch {
	case r.Agent != nil:
		hr.SetBasicAuth(r.Agent.HubID, r.Agent.Key)
	case r.Device != "":
		hr.Header.Set("Authorization", "Bearer "+r.Device)
	}
	if body != nil {
		hr.Header.Set("Content-Type", "application/json")
	}
	for k, v := range r.Headers {
		hr.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(hr)
	if err != nil {
		e.T.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := Resp{Status: res.StatusCode, Text: string(raw), Header: res.Header}
	if len(bytes.TrimSpace(raw)) > 0 {
		var v any
		if json.Unmarshal(raw, &v) == nil {
			out.Body = v
		}
	}
	return out
}

// Get walks a dotted path ("error.code", "answer.option_ids.0") through the decoded body. It returns nil when anything is missing.
func (r Resp) Get(path string) any {
	cur := r.Body
	for _, part := range strings.Split(path, ".") {
		switch x := cur.(type) {
		case map[string]any:
			cur = x[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			cur = x[i]
		default:
			return nil
		}
	}
	return cur
}

// Has reports whether the dotted path exists in the body (even when its value is null).
func (r Resp) Has(path string) bool {
	parts := strings.Split(path, ".")
	cur := r.Body
	for i, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		v, present := m[part]
		if !present {
			return false
		}
		if i == len(parts)-1 {
			return true
		}
		cur = v
	}
	return false
}

// Str returns the string at path ("" when absent or not a string).
func (r Resp) Str(path string) string { s, _ := r.Get(path).(string); return s }

// Num returns the number at path (0 when absent).
func (r Resp) Num(path string) float64 { f, _ := r.Get(path).(float64); return f }

// Bool returns the boolean at path.
func (r Resp) Bool(path string) bool { b, _ := r.Get(path).(bool); return b }

// List returns the array at path.
func (r Resp) List(path string) []any { l, _ := r.Get(path).([]any); return l }

// Obj returns the object at path.
func (r Resp) Obj(path string) M { m, _ := r.Get(path).(map[string]any); return m }

// Tenant is a signed-up account with handles that carry its own credentials.
type Tenant struct {
	e        *Env
	HubID    string
	Agent    Agent
	Device   string
	User     *core.User
	KeyID    string
	DeviceID string
}

// Signup registers a fresh tenant. reachable controls whether the recording channel can reach it (require_delivery).
func (e *Env) Signup(reachable ...bool) *Tenant {
	e.T.Helper()
	reach := true
	if len(reachable) > 0 {
		reach = reachable[0]
	}
	r := e.API("POST", "/v1/register", Req{Body: M{"device_name": "test phone"}})
	if r.Status != 201 {
		e.T.Fatalf("register failed: %d %s", r.Status, r.Text)
	}
	hubID := r.Str("hub_id")
	user, err := e.Hub.Accounts.UserByHubID(context.Background(), hubID)
	if err != nil || user == nil {
		e.T.Fatalf("new user not found: %v", err)
	}
	if reach {
		e.Chan.SetReachable(user.ID, true)
	}
	return &Tenant{e: e, HubID: hubID, Agent: Agent{HubID: hubID, Key: r.Str("agent_key.secret")}, Device: r.Str("device.credential"),
		User: user, KeyID: r.Str("agent_key.id"), DeviceID: r.Str("device.id")}
}

// On returns the same account (same credentials) bound to another Env, typically the one Env.Restart returned.
func (t *Tenant) On(e *Env) *Tenant {
	c := *t
	c.e = e
	return &c
}

// DefaultAsk is the body Ask starts from: an approval (source=api, so no grace period: pushed immediately unless overridden).
func DefaultAsk() M {
	return M{"type": "approval", "title": "Run tests", "action": M{"kind": "bash", "command": "npm test"}}
}

// Ask creates an ask as the tenant's agent key. patch is merged into DefaultAsk (Absent deletes keys).
func (t *Tenant) Ask(patch M) Resp { return t.AskAs(&t.Agent, patch) }

// AskAs is Ask with other credentials.
func (t *Tenant) AskAs(who *Agent, patch M) Resp {
	t.e.T.Helper()
	return t.e.API("POST", "/v1/asks", Req{Agent: who, Body: Merge(DefaultAsk(), patch)})
}

// Get reads an ask as the agent. qs is a query string such as "?wait=5".
func (t *Tenant) Get(id, qs string) Resp {
	return t.e.API("GET", "/v1/asks/"+id+qs, Req{Agent: &t.Agent})
}

// Cancel cancels an ask as the agent.
func (t *Tenant) Cancel(id string, body M) Resp {
	if body == nil {
		body = M{}
	}
	return t.e.API("POST", "/v1/asks/"+id+"/cancel", Req{Agent: &t.Agent, Body: body})
}

// View is the device's view of an ask (what the phone shows, including the nonce).
func (t *Tenant) View(id string) Resp { return t.e.API("GET", "/v1/asks/"+id, Req{Device: t.Device}) }

// Answer fetches the ask for its nonce and then answers it. body defaults to approving with the "allow" option.
func (t *Tenant) Answer(id string, body M) Resp {
	t.e.T.Helper()
	if body == nil {
		body = M{"action": "accept", "option_id": "allow"}
	}
	nonce := t.View(id).Str("nonce")
	if nonce == "" {
		nonce = "missing"
	}
	return t.e.API("POST", "/v1/asks/"+id+"/answer", Req{Device: t.Device, Body: Merge(M{"nonce": nonce}, body)})
}

// AnswerRaw answers with exactly body (no nonce added).
func (t *Tenant) AnswerRaw(id string, body any) Resp {
	return t.e.API("POST", "/v1/asks/"+id+"/answer", Req{Device: t.Device, Body: body})
}

// Until polls fn until it returns true or the timeout passes.
func Until(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for condition")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
