// Package httpapi is the hub's HTTP surface (docs/API.md): routing, authentication, rate limits and the wire format.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
	"github.com/c4po/unstick/hub/internal/herr"
	"github.com/c4po/unstick/hub/internal/hub"
	"github.com/c4po/unstick/hub/internal/ids"
	"github.com/c4po/unstick/hub/internal/metrics"
	"github.com/c4po/unstick/hub/internal/model"
	"github.com/c4po/unstick/hub/internal/testreq"
	"github.com/c4po/unstick/hub/internal/validate"
	"github.com/jackc/pgx/v5/pgconn"
)

// MaxWaitSec is the longest long-poll the hub holds ("long_poll_max_sec"). Anything in front of the hub (a load balancer) must
// keep connections open for longer than this.
const MaxWaitSec = 50

const (
	askIDPat = `(ask_[0-9A-Z]{26})`
	keyIDPat = `(key_[0-9A-Z]{20})`
	devIDPat = `(dev_[0-9A-Z]{20})`
)

type kinds uint8

const (
	public kinds = 0
	agent  kinds = 1 << iota
	device
)

func (k kinds) has(kind string) bool {
	return (kind == "agent" && k&agent != 0) || (kind == "device" && k&device != 0)
}

func (k kinds) String() string {
	var p []string
	if k&agent != 0 {
		p = append(p, "agent")
	}
	if k&device != 0 {
		p = append(p, "device")
	}
	return strings.Join(p, " or ")
}

// reqCtx is what a route handler gets.
type reqCtx struct {
	w    http.ResponseWriter
	r    *http.Request
	m    []string // regexp submatches of the path
	auth *core.Auth
	ip   string
}

type route struct {
	method string
	re     *regexp.Regexp
	kinds  kinds
	fn     func(c *reqCtx) error
}

// Server is the HTTP handler of one hub.
type Server struct {
	hub    *hub.Hub
	log    *slog.Logger
	routes []route

	authFails    *window
	registers    *window
	testRequests *window

	requests *metrics.CounterVec
	latency  *metrics.HistogramVec
}

// New builds the handler.
func New(h *hub.Hub) *Server {
	s := &Server{
		hub: h, log: h.Log,
		authFails:    newWindow(h.Clock, 60_000),
		registers:    newWindow(h.Clock, 3_600_000),
		testRequests: newWindow(h.Clock, 3_600_000),
	}
	s.requests = h.Metrics.Counter("unstick_http_requests_total", "HTTP requests by route and status code.", "route", "code")
	s.latency = h.Metrics.Histogram("unstick_http_request_seconds", "HTTP request duration by route (long-polls included).", metrics.LatencyBuckets, "route")
	h.TickHooks = append(h.TickHooks, s.authFails.prune, s.registers.prune, s.testRequests.prune)
	s.routesPublic()
	s.routesAccount()
	s.routesAsks()
	return s
}

func (s *Server) add(method, pattern string, k kinds, fn func(c *reqCtx) error) {
	s.routes = append(s.routes, route{method: method, re: regexp.MustCompile("^" + pattern + "$"), kinds: k, fn: fn})
}

func (s *Server) now() int64 { return s.hub.Clock.NowMS() }

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

var idScrub = regexp.MustCompile(`ask_[0-9A-Z]{26}|(key|dev)_[0-9A-Z]{20}`)

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	t0 := s.now()
	wall := time.Now()
	w := &statusWriter{ResponseWriter: rw, status: 200}
	label := "-"
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("panic", "error", fmt.Sprint(p))
			if w.status == 200 {
				sendError(w, herr.New(500, "internal", "internal error"))
			}
		}
		s.log.Info("req", "method", r.Method, "route", label, "status", w.status, "ms", s.now()-t0)
		s.requests.Inc(label, strconv.Itoa(w.status))
		s.latency.Observe(time.Since(wall).Seconds(), label)
	}()
	ip := clientIP(r, s.hub.Cfg.TrustedProxyHops)
	for _, rt := range s.routes {
		if rt.method != r.Method {
			continue
		}
		m := rt.re.FindStringSubmatch(r.URL.Path)
		if m == nil {
			continue
		}
		label = rt.method + " " + idScrub.ReplaceAllString(r.URL.Path, ":id")
		c := &reqCtx{w: w, r: r, m: m, ip: ip}
		var err error
		if rt.kinds != public {
			if c.auth, err = s.authenticate(r, rt.kinds, ip); err != nil {
				s.fail(w, err)
				return
			}
		}
		if err := rt.fn(c); err != nil {
			s.fail(w, err)
		}
		return
	}
	sendError(w, herr.New(404, "not_found", "no such route"))
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	if he := asHerr(err); he != nil {
		sendError(w, he)
		return
	}
	// Postgres cannot store a NUL character (text: 22021, jsonb "\u0000": 22P05). Nobody legitimate sends one in a free-text field
	// (meta, thread, a device name…), so it is the client's mistake — a 400, not an internal error.
	var pe *pgconn.PgError
	if errors.As(err, &pe) && (pe.Code == "22021" || pe.Code == "22P05") {
		sendError(w, herr.BadRequest("text must not contain NUL characters"))
		return
	}
	s.log.Error("unhandled error", "error", err.Error())
	sendError(w, herr.New(500, "internal", "internal error"))
}

// authenticate verifies first and counts only FAILURES: credentials are 256-bit, so checking them is cheap and gives a guesser
// nothing, while refusing a valid key because someone else behind the same address (shared NAT, a proxy) guessed wrong would hand
// any stranger a lock-out switch.
func (s *Server) authenticate(r *http.Request, k kinds, ip string) (*core.Auth, error) {
	h := r.Header.Get("Authorization")
	auth := &core.Auth{}
	var err error
	switch {
	case hasPrefixFold(h, "Basic") && len(h) > 5 && isSpace(h[5]):
		auth, err = s.hub.Accounts.AuthAgent(r.Context(), h, ip)
	case hasPrefixFold(h, "Bearer") && len(h) > 6 && isSpace(h[6]):
		auth, err = s.hub.Accounts.AuthDevice(r.Context(), h)
	}
	if err != nil {
		return nil, err
	}
	if !auth.OK {
		cfg := s.hub.Cfg
		overIP := s.authFails.hit("ip:"+ip) > cfg.AuthFailPerMin
		// Per-account budget: an attacker guessing at someone's hub_id burns THEIR address budget; the account's own budget only
		// ever throttles further failures. Every failure — unknown id, wrong key, revoked key, deleted account — is the same 401.
		overHub := auth.HubID != "" && s.authFails.hit("hub:"+auth.HubID) > cfg.AuthFailPerHub
		if overHub {
			return nil, herr.New(429, "rate_limited", "too many failed attempts").WithRetryAfter(s.authFails.retryAfter("hub:" + auth.HubID))
		}
		if overIP {
			return nil, herr.New(429, "rate_limited", "too many failed attempts").WithRetryAfter(s.authFails.retryAfter("ip:" + ip))
		}
		return nil, herr.New(401, "unauthorized", "invalid credentials")
	}
	if !k.has(auth.Kind) {
		return nil, herr.New(403, "forbidden", "this endpoint needs "+k.String()+" credentials")
	}
	return auth, nil
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

// ───────────────────────── public ─────────────────────────

func (s *Server) routesPublic() {
	cfg := s.hub.Cfg
	s.add("GET", "/healthz", public, func(c *reqCtx) error {
		send(c.w, 200, map[string]any{"ok": true}, nil)
		return nil
	})
	// Readiness (should the load balancer send traffic here?) is separate from liveness (is the process alive?): a replica whose
	// database or wake-up listener is down must be taken out of rotation, not restarted.
	s.add("GET", "/readyz", public, func(c *reqCtx) error {
		if err := s.hub.Ready(c.r.Context()); err != nil {
			send(c.w, 503, map[string]any{"ok": false, "error": err.Error()}, nil)
			return nil
		}
		send(c.w, 200, map[string]any{"ok": true}, nil)
		return nil
	})

	s.add("GET", "/v1/capabilities", public, func(c *reqCtx) error {
		send(c.w, 200, map[string]any{
			"api":            "v1",
			"types":          []string{"approval", "choice", "text", "notify"},
			"effects":        []string{"allow", "deny"},
			"answer_actions": []string{"accept", "decline", "defer"},
			"limits": map[string]any{
				"title": validate.Limits.Title, "body": validate.Limits.Body, "option_label": validate.Limits.Label, "options": validate.Limits.Options,
				"ttl_sec":             map[string]any{"default": cfg.DefaultTTLSec, "max": cfg.MaxTTLSec},
				"push_after_sec":      map[string]any{"default_hook_approval": cfg.GraceSec},
				"max_pending_per_key": cfg.MaxPendingPerKey,
				"rate_per_min":        cfg.RatePerMin,
				"daily_quota":         cfg.DailyQuota,
				"long_poll_max_sec":   MaxWaitSec,
			},
			"registration":    cfg.Registration,
			"min_app_version": nil,
			"server_time":     ids.ISO(s.now()),
		}, nil)
		return nil
	})

	s.add("POST", "/v1/register", public, func(c *reqCtx) error {
		if cfg.Registration == "closed" {
			return herr.New(403, "registration_closed", "sign-ups are closed on this server")
		}
		if cfg.RegisterToken != "" && !ids.SafeEqual(c.r.Header.Get("X-Register-Token"), cfg.RegisterToken) {
			return herr.New(403, "registration_closed", "sign-ups need an invitation on this server")
		}
		if s.registers.hit("ip:"+c.ip) > cfg.RegisterPerHour {
			return herr.New(429, "rate_limited", "too many sign-ups from this address").WithRetryAfter(s.registers.retryAfter("ip:" + c.ip))
		}
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		o := core.RegisterOpts{}
		if n, ok := b["device_name"].(string); ok {
			o.DeviceName = truncRunes(n, 80)
		}
		tok, _ := b["apns_token"].(string)
		env, _ := b["apns_env"].(string)
		if core.ValidApnsToken(tok) && (env == "sandbox" || env == "production") {
			o.ApnsToken, o.ApnsEnv = strings.ToLower(tok), env
		}
		out, err := s.hub.Accounts.Register(c.r.Context(), o)
		if err != nil {
			return err
		}
		send(c.w, 201, map[string]any{
			"hub_id":    out.HubID,
			"agent_key": map[string]any{"id": out.KeyID, "name": out.KeyName, "scope": out.KeyScope, "secret": out.KeySecret},
			"device":    map[string]any{"id": out.DeviceID, "credential": out.DeviceCred},
			"note":      "The agent key secret and the device credential are shown once and cannot be recovered.",
		}, nil)
		return nil
	})
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// ───────────────────────── account, keys, devices ─────────────────────────

func (s *Server) routesAccount() {
	acc := s.hub.Accounts

	s.add("GET", "/v1/me", agent|device, func(c *reqCtx) error {
		u := c.auth.User
		common := map[string]any{
			"hub_id": ids.FormatHubID(u.HubID), "paused": u.Paused, "away": s.hub.Store.IsAway(u), "away_until": isoMS(u.AwayUntil), "created_at": ids.ISO(u.CreatedAt),
		}
		if c.auth.Kind == "agent" {
			common["key"] = acc.MakeKeyView(c.auth.Key)
			common["notifiers"] = s.hub.Notifier.Channels()
			send(c.w, 200, common, nil)
			return nil
		}
		keys, err := acc.ListKeys(c.r.Context(), u)
		if err != nil {
			return err
		}
		devs, err := acc.ListDevices(c.r.Context(), u, c.auth.Device.ID)
		if err != nil {
			return err
		}
		usage, err := acc.Usage(c.r.Context(), u)
		if err != nil {
			return err
		}
		common["keys"], common["devices"], common["usage"] = keys, devs, usage
		common["announce"] = u.Announce
		common["notifiers"] = s.hub.Notifier.Channels()
		send(c.w, 200, common, nil)
		return nil
	})

	s.add("DELETE", "/v1/me", device, func(c *reqCtx) error {
		if err := acc.DeleteUser(c.r.Context(), c.auth.User); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"ok": true, "deleted": true}, nil)
		return nil
	})

	s.add("POST", "/v1/pause", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		paused, ok := b["paused"].(bool)
		if !ok {
			return herr.BadRequest("paused must be a boolean")
		}
		if err := acc.SetPaused(c.r.Context(), c.auth.User, paused); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"paused": paused}, nil)
		return nil
	})

	// Notification preferences. Only the human's device may change them (an agent must not be able to make itself louder).
	s.add("PUT", "/v1/prefs", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		on, ok := b["announce"].(bool)
		if !ok {
			return herr.BadRequest("announce must be a boolean")
		}
		if err := acc.SetAnnounce(c.r.Context(), c.auth.User, on); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"announce": on}, nil)
		return nil
	})

	// Away mode only changes the push grace period; it grants nothing, so ask-scope keys may set it too.
	s.add("PUT", "/v1/presence", agent|device, func(c *reqCtx) error {
		if c.auth.Kind == "agent" && c.auth.Key.Scope != "ask" {
			return herr.New(403, "scope", "this key is notify-only")
		}
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		away, ok := b["away"].(bool)
		if !ok {
			return herr.BadRequest("away must be a boolean")
		}
		forSec := 0
		if v, present := b["for_sec"]; present {
			f, isNum := v.(float64)
			if !isNum || f != float64(int(f)) || f < 60 || f > 7*86_400 {
				return herr.BadRequest("for_sec must be 60..604800")
			}
			forSec = int(f)
		}
		if err := acc.SetAway(c.r.Context(), c.auth.User, away, forSec); err != nil {
			return err
		}
		var until any
		if away && forSec > 0 {
			until = ids.ISO(s.now() + int64(forSec)*1000)
		}
		send(c.w, 200, map[string]any{"away": away, "away_until": until}, nil)
		return nil
	})

	s.add("GET", "/v1/keys", device, func(c *reqCtx) error {
		keys, err := acc.ListKeys(c.r.Context(), c.auth.User)
		if err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"keys": keys}, nil)
		return nil
	})

	s.add("POST", "/v1/keys", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		k, err := acc.CreateKey(c.r.Context(), c.auth.User, b)
		if err != nil {
			return err
		}
		send(c.w, 201, map[string]any{"id": k.ID, "name": k.Name, "scope": k.Scope, "secret": k.Secret, "hub_id": ids.FormatHubID(c.auth.User.HubID)}, nil)
		return nil
	})

	s.add("POST", "/v1/keys/"+keyIDPat+"/rotate", device, func(c *reqCtx) error {
		out, err := acc.RotateKey(c.r.Context(), c.auth.User, c.m[1])
		if err != nil {
			return err
		}
		send(c.w, 200, out, nil)
		return nil
	})

	s.add("POST", "/v1/keys/"+keyIDPat+"/pause", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		paused := true
		if v, ok := b["paused"].(bool); ok && !v {
			paused = false
		}
		out, err := acc.PauseKey(c.r.Context(), c.auth.User, c.m[1], paused)
		if err != nil {
			return err
		}
		send(c.w, 200, out, nil)
		return nil
	})

	s.add("DELETE", "/v1/keys/"+keyIDPat, device, func(c *reqCtx) error {
		if err := acc.RevokeKey(c.r.Context(), c.auth.User, c.m[1]); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"ok": true}, nil)
		return nil
	})

	s.add("GET", "/v1/devices", device, func(c *reqCtx) error {
		devs, err := acc.ListDevices(c.r.Context(), c.auth.User, c.auth.Device.ID)
		if err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"devices": devs}, nil)
		return nil
	})

	s.add("PUT", "/v1/devices", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		if err := acc.SetApnsToken(c.r.Context(), c.auth.Device, b); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"ok": true}, nil)
		return nil
	})

	s.add("DELETE", "/v1/devices/"+devIDPat, device, func(c *reqCtx) error {
		if err := acc.RevokeDevice(c.r.Context(), c.auth.User, c.m[1]); err != nil {
			return err
		}
		send(c.w, 200, map[string]any{"ok": true}, nil)
		return nil
	})
}

func isoMS(ms *int64) *string {
	if ms == nil {
		return nil
	}
	v := ids.ISO(*ms)
	return &v
}

// ───────────────────────── asks ─────────────────────────

type createOpts struct {
	forceType string
	mapBody   func(map[string]any) map[string]any
	body      map[string]any
}

// withExtra renders an agent view with additional top-level fields next to it.
type withDelivery struct {
	core.AgentView
	Delivery any `json:"delivery"`
}

type deduplicated struct {
	core.AgentView
	Deduplicated bool `json:"deduplicated"`
}

func (s *Server) agentView(a *model.Ask, interval int) core.AgentView {
	return core.MakeAgentView(a, s.now(), interval)
}

func (s *Server) createAsk(c *reqCtx, o createOpts) error {
	ctx := c.r.Context()
	user, key := c.auth.User, c.auth.Key
	if user.Paused {
		return herr.New(409, "paused", "this account is paused (approve off)")
	}
	if key.Paused {
		return herr.New(403, "key_paused", "this key is paused")
	}
	body := o.body
	if body == nil {
		v, err := readJSON(c.r)
		if err != nil {
			return err
		}
		m, ok := v.(map[string]any)
		if !ok {
			return herr.BadRequest("JSON object body required")
		}
		body = m
	}
	if o.mapBody != nil {
		body = o.mapBody(body)
	}
	cfg := s.hub.Cfg
	in, err := validate.Ask(body, validate.Config{DefaultTTLSec: cfg.DefaultTTLSec, MaxTTLSec: cfg.MaxTTLSec}, o.forceType)
	if err != nil {
		return err
	}
	if key.Scope == "notify_only" && in.Type != "notify" {
		return herr.New(403, "scope", "this key can only send notifications")
	}
	res, err := s.hub.Store.CreateAsk(ctx, user, key, in)
	if err != nil {
		return err
	}
	if !res.Created {
		send(c.w, 200, deduplicated{s.agentView(res.Row, 0), true}, nil)
		return nil
	}
	row := res.Row
	if in.RequireDelivery && !s.hub.Notifier.Reachable(ctx, user.ID) {
		u, err := s.hub.Store.MarkUndeliverable(ctx, row)
		if err != nil {
			return err
		}
		if u == nil {
			u = row
		}
		return herr.New(424, "undeliverable", "no reachable device for this account").WithState(s.agentView(u, 0))
	}
	var delivery any = map[string]any{"deferred_until": ids.ISO(row.PushAt)}
	if row.PushAt <= s.now() {
		d, err := s.hub.PushNow(ctx, row)
		if err != nil {
			return err
		}
		delivery = d
	}
	fresh, err := s.hub.Store.GetOwn(ctx, key.ID, row.ID)
	if err != nil {
		return err
	}
	if fresh == nil {
		fresh = row
	}
	send(c.w, 201, withDelivery{s.agentView(fresh, 0), delivery}, nil)
	return nil
}

var levelRisk = map[string]string{"info": "low", "warn": "medium", "urgent": "high"}

func (s *Server) routesAsks() {
	st := s.hub.Store

	s.add("POST", "/v1/asks", agent, func(c *reqCtx) error { return s.createAsk(c, createOpts{}) })

	// One-way notice. `level` maps onto risk so an "urgent" notice can break through Focus like a high-risk ask.
	s.add("POST", "/v1/notify", agent, func(c *reqCtx) error {
		return s.createAsk(c, createOpts{forceType: "notify", mapBody: func(b map[string]any) map[string]any {
			out := make(map[string]any, len(b)+3)
			for k, v := range b {
				out[k] = v
			}
			out["mode"] = "async"
			if out["ttl_sec"] == nil {
				out["ttl_sec"] = float64(3600)
			}
			if out["risk"] == nil {
				risk := "low"
				if lv, ok := b["level"].(string); ok && levelRisk[lv] != "" {
					risk = levelRisk[lv]
				}
				out["risk"] = risk
			}
			return out
		}})
	})

	// "Send a test request" in the app: a sample ask from the hidden "Unstick test" sender to this account's own devices. It lets a
	// person (and App Review) try the whole flow without an agent. Device credentials only; rate limited per account.
	// Body (optional): {type: approval|choice|text (default approval), lang: "en"|"zh"|a BCP 47 tag starting with one of them}.
	s.add("POST", "/v1/test-request", device, func(c *reqCtx) error {
		ctx := c.r.Context()
		user := c.auth.User
		in, err := readObject(c.r)
		if err != nil {
			return err
		}
		typ := "approval"
		if v, ok := in["type"]; ok && v != nil {
			typ, _ = v.(string)
		}
		lang := s.hub.Cfg.Lang
		if v, present := in["lang"]; present {
			ls, isStr := v.(string)
			if !isStr {
				return herr.BadRequest("lang must be a string")
			}
			if l := testreq.Language(ls); l != "" {
				lang = l
			}
		}
		body := testreq.Body(typ, lang)
		if body == nil {
			return herr.Badf("type must be one of %s", strings.Join(testreq.Types, ","))
		}
		key, err := s.hub.Accounts.TestSender(ctx, user)
		if err != nil {
			return err
		}
		// One waiting sample per type: pressing the button twice must not pile requests onto the phone.
		if waiting, err := st.PendingOfType(ctx, key.ID, typ); err != nil {
			return err
		} else if waiting != nil {
			send(c.w, 200, deduplicated{s.agentView(waiting, 0), true}, nil)
			return nil
		}
		if s.testRequests.hit("user:"+user.ID) > s.hub.Cfg.TestRequestsPerHour {
			return herr.New(429, "rate_limited", "too many test requests").WithRetryAfter(s.testRequests.retryAfter("user:" + user.ID))
		}
		c2 := *c
		a := *c.auth
		a.Key = key
		c2.auth = &a
		return s.createAsk(&c2, createOpts{body: body})
	})

	s.add("GET", "/v1/asks", agent|device, func(c *reqCtx) error {
		ctx := c.r.Context()
		q := c.r.URL.Query()
		if c.auth.Kind == "agent" {
			rows, err := st.ListOwn(ctx, c.auth.Key.ID, core.ListOwnOpts{Thread: q.Get("thread"), Status: q.Get("status"), Limit: q.Get("limit")})
			if err != nil {
				return err
			}
			views := make([]core.AgentView, 0, len(rows))
			for _, r := range rows {
				views = append(views, s.agentView(r, 0))
			}
			send(c.w, 200, map[string]any{"asks": views}, nil)
			return nil
		}
		opts := core.ListForDeviceOpts{Status: q.Get("status"), Limit: q.Get("limit")}
		if q.Has("after_seq") {
			opts.HasAfter, opts.AfterSeq = true, q.Get("after_seq")
		}
		out, err := st.ListForDevice(ctx, c.auth.User.ID, opts)
		if err != nil {
			return err
		}
		now := s.now()
		views := make([]core.DeviceView, 0, len(out.Rows))
		for _, r := range out.Rows {
			views = append(views, core.MakeDeviceView(r, now))
		}
		resp := map[string]any{"asks": views, "user_seq": out.UserSeq}
		if opts.HasAfter {
			resp["has_more"], resp["next_seq"] = out.HasMore, out.NextSeq
		}
		send(c.w, 200, resp, nil)
		return nil
	})

	s.add("GET", "/v1/asks/"+askIDPat, agent|device, s.getAsk)

	s.add("POST", "/v1/asks/"+askIDPat+"/cancel", agent, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		reason := "agent"
		if v, present := b["reason"]; present && v != nil {
			r, ok := v.(string)
			if !ok {
				r = "\x00" // not a string: never a valid reason
			}
			reason = r
		}
		row, err := st.CancelOwn(c.r.Context(), c.auth.Key.ID, c.m[1], reason, c.auth.Key.Name)
		if err != nil {
			return err
		}
		send(c.w, 200, s.agentView(row, 0), nil)
		return nil
	})

	s.add("POST", "/v1/asks/"+askIDPat+"/ack", agent, func(c *reqCtx) error {
		row, err := st.AckOwn(c.r.Context(), c.auth.Key.ID, c.m[1])
		if err != nil {
			return err
		}
		send(c.w, 200, s.agentView(row, 0), nil)
		return nil
	})

	s.add("POST", "/v1/asks/"+askIDPat+"/answer", device, func(c *reqCtx) error {
		ctx := c.r.Context()
		v, err := readJSON(c.r)
		if err != nil {
			return err
		}
		body, _ := v.(map[string]any) // nil for a non-object body: validate.Answer refuses it
		res, err := st.Answer(ctx, c.auth.User, c.auth.Device, c.m[1], body)
		if err != nil {
			return err
		}
		return s.sendDeviceView(c, res.Row.ID)
	})

	s.add("POST", "/v1/asks/"+askIDPat+"/receipts", device, func(c *reqCtx) error {
		b, err := readObject(c.r)
		if err != nil {
			return err
		}
		kind, _ := b["kind"].(string)
		if err := st.Receipt(c.r.Context(), c.auth.User, c.m[1], kind); err != nil {
			return err
		}
		return s.sendDeviceView(c, c.m[1])
	})
}

func (s *Server) sendDeviceView(c *reqCtx, id string) error {
	r, err := s.hub.Store.GetForDevice(c.r.Context(), c.auth.User.ID, id)
	if err != nil {
		return err
	}
	if r == nil {
		return herr.New(404, "not_found", "no such ask")
	}
	send(c.w, 200, core.MakeDeviceView(r, s.now()), nil)
	return nil
}

// getAsk: a device reads a pushed ask; an agent reads (and optionally long-polls) its own.
func (s *Server) getAsk(c *reqCtx) error {
	ctx := c.r.Context()
	st := s.hub.Store
	if c.auth.Kind == "device" {
		return s.sendDeviceView(c, c.m[1])
	}
	key, user := c.auth.Key, c.auth.User
	row, err := st.GetOwn(ctx, key.ID, c.m[1])
	if err != nil {
		return err
	}
	if row == nil {
		return herr.New(404, "not_found", "no such ask")
	}
	wait := min(max(jsParseInt(c.r.URL.Query().Get("wait")), 0), MaxWaitSec)
	if err := st.TouchLease(ctx, row); err != nil {
		return err
	}
	interval := 0
	switch {
	case row.Status == "pending" && wait > 0:
		if err := s.longPoll(c, row.ID, user.ID, wait); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil // the client went away; nobody to answer
		}
		if row, err = st.GetOwn(ctx, key.ID, c.m[1]); err != nil {
			return err
		}
		if row == nil {
			return herr.New(404, "not_found", "no such ask")
		}
		if err := st.TouchLease(ctx, row); err != nil {
			return err
		}
	case row.Status == "pending":
		if err := st.CheckPollInterval(row.ID); err != nil {
			return err
		}
		interval = s.hub.Cfg.PollIntervalSec
	}
	send(c.w, 200, s.agentView(row, interval), nil)
	return nil
}

func (s *Server) longPoll(c *reqCtx, askID, userID string, wait int) error {
	ctx := c.r.Context()
	waiterID := c.r.URL.Query().Get("waiter")
	if waiterID == "" {
		var b [6]byte
		_, _ = rand.Read(b[:])
		waiterID = "anon-" + hex.EncodeToString(b[:])
	}
	waiterID = truncRunes(waiterID, 64)
	// Register first, THEN look again: an answer that lands between the caller's read and this registration would otherwise be
	// missed and the agent would sleep the full wait. The registry enforces one waiter per ask and the per-account cap across
	// every hub instance (409 waiter_conflict / 429 too_many_waiters).
	w, err := s.hub.Store.Waiters().Register(ctx, core.WaitRequest{
		AskID: askID, UserID: userID, WaiterID: waiterID,
		MaxWait: time.Duration(wait) * time.Second, MaxPerUser: s.hub.Cfg.MaxWaitersPerUsr,
	})
	if err != nil {
		return err
	}
	defer w.Close()
	cur, err := s.hub.Store.GetOwn(ctx, c.auth.Key.ID, askID)
	if err != nil {
		return err
	}
	if cur != nil && cur.Status == "pending" {
		w.Wait(ctx, time.Duration(wait)*time.Second)
	}
	return nil
}

// Shutdown wakes every long-poll so connections end promptly when the server is stopping.
func (s *Server) Shutdown(ctx context.Context) { s.hub.Store.Waiters().WakeAll("shutdown") }
