package test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/c4po/unstick/hub/internal/core"
	. "github.com/c4po/unstick/hub/internal/testhub"
)

// Restart recovery (D1), concurrency, hostile clients and the state-machine invariants (D6),
// ported from server/test/chaos.test.mjs. A "restart" is Env.Restart: a new hub (pool, channels, memory) over the same database and clock.

func TestRestartRecovery(t *testing.T) {
	t.Run("nothing is lost across a restart: credentials, pending asks, nonces and counters all survive", func(t *testing.T) {
		h1 := Start(t)
		tn := h1.Signup()
		pending := tn.Ask(uniq(nil))
		grace := tn.Ask(uniq(M{"source": "hook"}))
		nonce := tn.View(pending.Str("id")).Str("nonce")
		seqBefore := dbInt(t, h1, `SELECT seq FROM users WHERE id = $1`, tn.User.ID)

		h2 := h1.Restart()
		tn2 := tn.On(h2)
		h2.Chan.SetReachable(tn.User.ID, true)
		// same credentials still work against the new process
		eq(t, h2.API("GET", "/v1/me", Req{Agent: &tn.Agent}).Status, 200, "agent after restart")
		// the pending ask is still pending and answerable with the nonce the phone already has
		ans := h2.API("POST", "/v1/asks/"+pending.Str("id")+"/answer", Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": nonce}})
		eq(t, ans.Status, 200, "answer with the old nonce")
		// the ask still in its grace period gets pushed on schedule by the NEW process
		eq(t, h2.API("GET", "/v1/asks/"+grace.Str("id"), Req{Device: tn.Device}).Status, 404, "device before the grace period ends")
		h2.Advance(31 * time.Second)
		h2.Tick()
		eq(t, len(h2.Chan.Of("requested", grace.Str("id"))), 1, "pushes of the grace ask")
		eq(t, h2.API("GET", "/v1/asks/"+grace.Str("id"), Req{Device: tn.Device}).Status, 200, "device after the push")
		// counters keep climbing, never restart
		after := tn2.Ask(M{"title": "after", "action": M{"kind": "bash", "command": "echo after"}})
		eq(t, after.Status, 201, "create after restart")
		must(t, dbInt(t, h2, `SELECT seq FROM asks WHERE id = $1`, after.Str("id")) > seqBefore, "the sequence went backwards")
	})

	t.Run("asks that came due while the hub was down are handled at startup, before it takes traffic", func(t *testing.T) {
		h1 := Start(t)
		tn := h1.Signup()
		willExpire := tn.Ask(uniq(M{"ttl_sec": 60}))
		dueForPush := tn.Ask(uniq(M{"source": "hook"}))
		agentGone := tn.Ask(uniq(nil))
		h1.Shutdown()

		h1.Advance(5 * time.Minute) // five minutes of downtime
		h2 := h1.Restart()
		row := func(id string) (status string, reason *string) {
			err := h2.Pool.QueryRow(context.Background(), `SELECT status, status_reason FROM asks WHERE id = $1`, id).Scan(&status, &reason)
			must(t, err == nil, "row %s: %v", id, err)
			return
		}
		st, _ := row(willExpire.Str("id"))
		eq(t, st, "expired", "the ask whose ttl ran out")
		st, reason := row(agentGone.Str("id"))
		must(t, (reason != nil && *reason == "agent_gone") || st == "expired", "the abandoned ask is %s/%v", st, reason)
		// the hook ask was past its grace period AND past its ttl (300 s): it expired rather than being pushed late
		st, _ = row(dueForPush.Str("id"))
		eq(t, st, "expired", "the hook ask")
	})

	// The Node hub refused a database written by a NEWER server. The Go hub deliberately does the opposite (rolling updates: old pods keep
	// running against the schema the new release already migrated) and refuses an OLDER one.
	t.Run("a database older than the server needs is refused at start-up; a newer one is fine (rolling updates)", func(t *testing.T) {
		h := Start(t)
		schema := fmt.Sprintf("t_chk_%x", time.Now().UnixNano())
		ctx := context.Background()
		_, err := h.Pool.Exec(ctx, "CREATE SCHEMA "+schema)
		must(t, err == nil, "create schema: %v", err)
		pool, err := core.Open(ctx, DatabaseURL(), 2, schema)
		must(t, err == nil, "open: %v", err)
		t.Cleanup(func() {
			pool.Close()
			_, _ = h.Pool.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		})
		err = core.CheckSchema(ctx, pool)
		must(t, err != nil && strings.Contains(err.Error(), "older than this server needs"), "an unmigrated database was accepted: %v", err)
		must(t, core.Migrate(ctx, pool) == nil, "migrate")
		must(t, core.CheckSchema(ctx, pool) == nil, "a migrated database was refused")
		_, err = pool.Exec(ctx, `INSERT INTO goose_db_version(version_id, is_applied) VALUES (99, true)`)
		must(t, err == nil, "fake a newer schema: %v", err)
		must(t, core.CheckSchema(ctx, pool) == nil, "a newer database was refused")
	})
}

func TestConcurrency(t *testing.T) {
	t.Run("20 simultaneous creates with one idempotency key make exactly one ask", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		bodies := make([]M, 20)
		for i := range bodies {
			bodies[i] = uniq(M{"idempotency_key": "same-tool-use"})
		}
		rs := make([]Resp, 20)
		inParallel(20, func(i int) { rs[i] = tn.Ask(bodies[i]) })
		seen, created := map[string]bool{}, 0
		for _, r := range rs {
			seen[r.Str("id")] = true
			if r.Status == 201 {
				created++
			}
		}
		eq(t, len(seen), 1, "distinct ids")
		eq(t, created, 1, "201 responses")
		eq(t, dbInt(t, h, `SELECT COUNT(*) FROM asks`), 1, "rows")
	})

	t.Run("40 distinct simultaneous creates: all succeed, ids and binding codes are unique", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_RATE_PER_MIN": "1000"}})
		tn := h.Signup()
		bodies := make([]M, 40)
		for i := range bodies {
			bodies[i] = uniq(nil)
		}
		rs := make([]Resp, 40)
		inParallel(40, func(i int) { rs[i] = tn.Ask(bodies[i]) })
		ids, codes := map[string]bool{}, map[string]bool{}
		for _, r := range rs {
			eq(t, r.Status, 201, "status "+r.Text)
			ids[r.Str("id")], codes[r.Str("binding_code")] = true, true
		}
		eq(t, len(ids), 40, "distinct ids")
		eq(t, len(codes), 40, "distinct binding codes")
		eq(t, dbInt(t, h, `SELECT COUNT(DISTINCT seq) FROM asks WHERE user_id = $1`, tn.User.ID), 40, "distinct seqs")
	})

	t.Run("answer racing against cancel: exactly one terminal state, and both callers see the same truth", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		for i := 0; i < 15; i++ {
			id := tn.Ask(uniq(nil)).Str("id")
			nonce := tn.View(id).Str("nonce")
			var ans, can Resp
			inParallel(2, func(k int) {
				if k == 0 {
					ans = h.API("POST", "/v1/asks/"+id+"/answer", Req{Device: tn.Device, Body: M{"action": "accept", "option_id": "allow", "nonce": nonce}})
				} else {
					can = tn.Cancel(id, M{"reason": "answered_locally"})
				}
			})
			final := tn.View(id)
			status := final.Str("status")
			must(t, status == "answered" || status == "cancelled", "round %d: final status %q", i, status)
			eq(t, can.Str("status"), status, fmt.Sprintf("round %d: cancel reports the winner", i))
			if status == "answered" {
				eq(t, ans.Status, 200, fmt.Sprintf("round %d: answer", i))
			} else {
				eq(t, ans.Status, 409, fmt.Sprintf("round %d: answer", i))
			}
			eq(t, final.Num("version"), 2.0, fmt.Sprintf("round %d: version", i))
		}
	})

	t.Run("ten tenants hammering at once never see each other’s answers", func(t *testing.T) {
		h := Start(t, Options{Env: map[string]string{"HUB_RATE_PER_MIN": "1000", "HUB_REGISTER_PER_HOUR": "1000"}})
		tenants := make([]*Tenant, 10)
		bodies := make([][]M, 10)
		for ti := range tenants {
			tenants[ti] = h.Signup()
			for i := 0; i < 8; i++ {
				bodies[ti] = append(bodies[ti], uniq(M{"title": fmt.Sprintf("tenant %d", ti)}))
			}
		}
		inParallel(10, func(ti int) {
			tn := tenants[ti]
			asks := make([]Resp, 8)
			inParallel(8, func(i int) { asks[i] = tn.Ask(bodies[ti][i]) })
			inParallel(8, func(i int) {
				tn.Answer(asks[i].Str("id"), M{"action": "accept", "option_id": "allow", "comment": fmt.Sprintf("T%d-%d", ti, i)})
			})
		})
		for ti, tn := range tenants {
			rows := h.API("GET", "/v1/asks?status=answered&limit=100", Req{Agent: &tn.Agent}).List("asks")
			eq(t, len(rows), 8, fmt.Sprintf("tenant %d answered asks", ti))
			for _, r := range rows {
				c, _ := r.(map[string]any)["answer"].(map[string]any)["comment"].(string)
				if !strings.HasPrefix(c, fmt.Sprintf("T%d-", ti)) {
					t.Errorf("tenant %d sees a foreign comment %q", ti, c)
				}
			}
		}
	})
}

func TestHostileClients(t *testing.T) {
	t.Run("garbage in, 4xx out, and the hub keeps serving", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		jsonHdr := map[string]string{"Content-Type": "application/json"}
		cases := []struct {
			name, method, path string
			raw                string
			wantOK             bool // tolerated (200): strange query strings on a valid GET
		}{
			{"invalid UTF-8 body", "POST", "/v1/asks", "\xff\xfe\xfd", false},
			{"null body", "POST", "/v1/asks", "null", false},
			{"string body", "POST", "/v1/asks", `"a string"`, false},
			{"form body", "POST", "/v1/asks", "title=x", false},
			{"not an id", "GET", "/v1/asks/not-an-id", "", false},
			{"unknown ask", "GET", "/v1/asks/ask_00000000000000000000000000", "", false},
			{"cancel of an unknown ask", "POST", "/v1/asks/ask_00000000000000000000000000/cancel", "", false},
			{"unknown route", "GET", "/v1/nothing", "", false},
			{"unsupported method", "PATCH", "/v1/asks", "", false},
			{"strange query string", "GET", "/v1/asks?limit=-5&status=%00&thread=" + strings.Repeat("x", 5000), "", true},
			{"NUL and 0xff in the path", "GET", "/%00%ff", "", false},
		}
		for _, c := range cases {
			r := h.API(c.method, c.path, Req{Agent: &tn.Agent, RawBody: c.raw, Headers: jsonHdr})
			// Everything malformed is a 4xx and never a 5xx.
			switch {
			case c.wantOK && r.Status != 200:
				t.Errorf("%s: got %d %s", c.name, r.Status, r.Text)
			case !c.wantOK && (r.Status < 400 || r.Status >= 500):
				t.Errorf("%s: got %d %s", c.name, r.Status, r.Text)
			}
		}
		for _, a := range []string{"Basic", "Basic !!!", "Basic bm9jb2xvbg==", "Bearer", "Bearer " + strings.Repeat("x", 10_000), "Digest abc", ""} {
			hdr := map[string]string{}
			if a != "" {
				hdr["Authorization"] = a
			}
			r := h.API("GET", "/v1/me", Req{Headers: hdr})
			if r.Status != 401 {
				t.Errorf("Authorization %.20q: got %d", a, r.Status)
			}
		}
		eq(t, tn.Ask(uniq(nil)).Status, 201, "still healthy")
		logs := h.Logs()
		must(t, !strings.Contains(logs, "unhandled error") && !strings.Contains(logs, `"panic"`), "the hub logged an internal error:\n%s", logs)
	})

	// The Node hub stored text in SQLite, which takes NUL characters; Postgres does not (text and jsonb both refuse them), so every
	// free-text field a client controls is tried here. Whatever the hub makes of it, it must not be a 5xx.
	t.Run("a NUL character in any free-text field is never an internal error", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		nul := "a\x00b"
		agentCalls := []struct {
			name string
			body M
		}{
			{"title", M{"title": nul}},
			{"body", M{"body": nul}},
			{"action command", M{"action": M{"kind": "bash", "command": nul}}},
			{"action detail", M{"action": M{"kind": "other", "detail": nul}}},
			{"meta value", M{"meta": M{"k": nul}}},
			{"meta key", M{"meta": M{nul: "v"}}},
			{"meta nested", M{"meta": M{"a": []any{M{"b": nul}}}}},
			{"thread", M{"thread": nul}},
			{"idempotency_key", M{"idempotency_key": nul}},
			{"corr", M{"corr": nul}},
			{"challenge", M{"challenge": nul}},
			{"text pattern", M{"type": "text", "action": Absent, "text": M{"pattern": nul}}},
			{"option label", M{"options": []any{M{"id": "a", "label": nul, "effect": "allow"}, M{"id": "d", "label": "no", "effect": "deny"}}}},
			{"option description", M{"options": []any{M{"id": "a", "label": "ok", "description": nul, "effect": "allow"}, M{"id": "d", "label": "no", "effect": "deny"}}}},
			{"option id", M{"options": []any{M{"id": nul, "label": "ok", "effect": "allow"}, M{"id": "d", "label": "no", "effect": "deny"}}}},
		}
		for _, c := range agentCalls {
			r := tn.Ask(uniq(c.body))
			if r.Status >= 500 {
				t.Errorf("ask with NUL in %s: %d %s", c.name, r.Status, r.Text)
			}
		}
		for _, c := range []struct {
			name, method, path string
			req                Req
		}{
			{"register device_name", "POST", "/v1/register", Req{Body: M{"device_name": nul}}},
			{"key name", "POST", "/v1/keys", Req{Device: tn.Device, Body: M{"name": nul}}},
			{"device name", "PUT", "/v1/devices", Req{Device: tn.Device, Body: M{"apns_token": strings.Repeat("cd", 32), "apns_env": "sandbox", "name": nul}}},
			{"notify title", "POST", "/v1/notify", Req{Agent: &tn.Agent, Body: M{"title": nul, "level": nul}}},
			{"cancel reason", "POST", "/v1/asks/ask_00000000000000000000000000/cancel", Req{Agent: &tn.Agent, Body: M{"reason": nul}}},
			{"receipt kind", "POST", "/v1/asks/ask_00000000000000000000000000/receipts", Req{Device: tn.Device, Body: M{"kind": nul}}},
			{"test-request lang", "POST", "/v1/test-request", Req{Device: tn.Device, Body: M{"lang": nul}}},
			{"query: thread, status", "GET", "/v1/asks?thread=a%00b&status=a%00b", Req{Agent: &tn.Agent}},
			{"query: device status", "GET", "/v1/asks?status=a%00b", Req{Device: tn.Device}},
			{"query: after_seq", "GET", "/v1/asks?after_seq=a%00b", Req{Device: tn.Device}},
			{"query: waiter", "GET", "/v1/asks/ask_00000000000000000000000000?wait=1&waiter=a%00b", Req{Agent: &tn.Agent}},
		} {
			if r := h.API(c.method, c.path, c.req); r.Status >= 500 {
				t.Errorf("%s: %d %s", c.name, r.Status, r.Text)
			}
		}
		// answers: a text answer and a comment from a (hostile) device
		x := tn.Ask(M{"type": "text", "action": Absent, "title": "say something", "text": M{"max_len": 50}})
		if r := tn.Answer(x.Str("id"), M{"action": "accept", "text": nul}); r.Status >= 500 {
			t.Errorf("text answer with NUL: %d %s", r.Status, r.Text)
		}
		a := tn.Ask(uniq(nil))
		if r := tn.Answer(a.Str("id"), M{"action": "accept", "option_id": "allow", "comment": nul, "device_id": nul, "idem": nul, "via": nul}); r.Status >= 500 {
			t.Errorf("approval answer with NUL: %d %s", r.Status, r.Text)
		}
		eq(t, tn.Ask(uniq(nil)).Status, 201, "still healthy")
	})

	t.Run("request logs never contain credentials, bodies or secrets", func(t *testing.T) {
		h := Start(t)
		tn := h.Signup()
		const token = "ghp_abcdefghijklmnopqrstuvwxyz0123456789"
		tn.Ask(uniq(M{"action": M{"kind": "bash", "command": "deploy --token " + token}}))
		h.API("GET", "/v1/me", Req{Agent: &Agent{HubID: tn.HubID, Key: "ahk_wrong"}})
		dump := h.Logs() + dbText(t, h, `SELECT data::text FROM audit WHERE data IS NOT NULL`)
		for _, secret := range []string{tn.Agent.Key, tn.Device, token, "ahk_wrong"} {
			if strings.Contains(dump, secret) {
				t.Errorf("log leaked %s…", secret[:8])
			}
		}
	})
}

// ───────────────────────── state-machine property test (D6) ─────────────────────────

func TestStateMachineInvariants(t *testing.T) {
	for _, seed := range []uint64{1, 2, 3, 7, 42, 1234} {
		t.Run(fmt.Sprintf("seed %d", seed), func(t *testing.T) { runStateMachine(t, seed) })
	}
}

type askRow struct {
	id, status                         string
	reason, answer                     *string
	version                            int
	seq                                int64
	answerNull, resolvedNull, pushNull bool
	reminded                           bool
}

func runStateMachine(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, seed*7919+1)) // seeded: a failing run replays from its seed
	h := Start(t, Options{Env: map[string]string{
		"HUB_RATE_PER_MIN": "100000", "HUB_DAILY_QUOTA": "100000", "HUB_MAX_PENDING_PER_KEY": "1000", "HUB_MAX_PENDING_PER_USER": "1000", "HUB_REMIND_SEC": "30",
	}})
	tn := h.Signup()
	k2ID, second := newKey(t, h, tn, "second", nil)
	ctx := context.Background()

	n := 0
	next := func() int { n++; return n }
	job := func(extra M) M {
		i := next()
		return Merge(M{"title": fmt.Sprintf("job %d", i), "action": M{"kind": "bash", "command": fmt.Sprintf("echo %d", i)}}, extra)
	}
	pickOf := func(xs ...string) string { return xs[rng.IntN(len(xs))] }
	pickWho := func() *Agent {
		if rng.IntN(2) == 0 {
			return &tn.Agent
		}
		return second
	}

	var ids []string
	pickID := func() string {
		if len(ids) == 0 {
			return ""
		}
		return ids[rng.IntN(len(ids))]
	}
	terminal := map[string]string{} // id -> the row as it was when it first became terminal
	lastVersion := map[string]int{}

	askType := func(id string) string {
		var typ string
		must(t, h.Pool.QueryRow(ctx, `SELECT type FROM asks WHERE id = $1`, id).Scan(&typ) == nil, "type of %s", id)
		return typ
	}

	type op struct {
		name string
		run  func()
	}
	ops := []op{
		{"create", func() {
			kind := pickOf("approval", "approval", "hook", "choice", "text", "notify")
			who := pickWho()
			var r Resp
			switch kind {
			case "choice":
				r = tn.AskAs(who, M{"type": "choice", "action": Absent, "title": fmt.Sprintf("c%d", next()), "options": []any{M{"id": "a", "label": "A"}, M{"id": "b", "label": "B"}}})
			case "text":
				r = tn.AskAs(who, M{"type": "text", "action": Absent, "title": fmt.Sprintf("t%d", next()), "text": M{"max_len": 10}})
			case "notify":
				r = h.API("POST", "/v1/notify", Req{Agent: who, Body: M{"title": fmt.Sprintf("n%d", next()), "require_ack": rng.Float64() < 0.5}})
			default:
				src := "api"
				if kind == "hook" {
					src = "hook"
				}
				// high-risk asks are the ones that get a reminder (the Node generator only made low-risk ones, so that path was never reached)
				r = tn.AskAs(who, job(M{"source": src, "ttl_sec": []int{10, 60, 300}[rng.IntN(3)], "risk": pickOf("low", "low", "high")}))
			}
			must(t, r.Status == 200 || r.Status == 201, "create (%s) unexpectedly failed: %d %s", kind, r.Status, r.Text)
			if r.Status == 201 {
				ids = append(ids, r.Str("id"))
			}
		}},
		{"answer", func() {
			id := pickID()
			if id == "" {
				return
			}
			var body M
			switch askType(id) {
			case "choice":
				body = M{"action": "accept", "option_ids": []any{"a"}}
			case "text":
				body = M{"action": "accept", "text": "hello"}
			case "notify":
				body = M{"action": "accept"}
			default:
				body = []M{{"action": "accept", "option_id": "allow"}, {"action": "decline", "reason": "env"}, {"action": "defer"}}[rng.IntN(3)]
			}
			tn.Answer(id, body)
		}},
		{"cancel", func() {
			if id := pickID(); id != "" {
				h.API("POST", "/v1/asks/"+id+"/cancel", Req{Agent: pickWho(), Body: M{"reason": core.CancelReasons[rng.IntN(4)]}})
			}
		}},
		{"advance", func() {
			h.Advance([]time.Duration{1 * time.Second, 5 * time.Second, 20 * time.Second, 40 * time.Second, 70 * time.Second}[rng.IntN(5)])
			h.Tick()
		}},
		{"replace", func() {
			if id := pickID(); id != "" {
				tn.Ask(job(M{"replaces": id}))
			}
		}},
		{"receipt", func() {
			if id := pickID(); id != "" {
				h.API("POST", "/v1/asks/"+id+"/receipts", Req{Device: tn.Device, Body: M{"kind": pickOf("seen", "delivered")}})
			}
		}},
		{"pauseKey", func() {
			if rng.Float64() < 0.15 {
				h.API("POST", "/v1/keys/"+k2ID+"/pause", Req{Device: tn.Device, Body: M{"paused": true}})
				h.API("POST", "/v1/keys/"+k2ID+"/pause", Req{Device: tn.Device, Body: M{"paused": false}})
			}
		}},
	}
	weighted := append([]op{ops[0], ops[0]}, ops...) // creation is weighted so there is always something to poke at

	for step := 0; step < 250; step++ {
		o := weighted[rng.IntN(len(weighted))]
		o.run()

		rows, err := h.Pool.Query(ctx, `SELECT id, status, status_reason, version, seq, answer IS NULL, answer::text, resolved_at IS NULL, pushed_at IS NULL, reminded_at IS NOT NULL
			FROM asks WHERE user_id = $1`, tn.User.ID)
		must(t, err == nil, "load asks: %v", err)
		var all []askRow
		for rows.Next() {
			var r askRow
			must(t, rows.Scan(&r.id, &r.status, &r.reason, &r.version, &r.seq, &r.answerNull, &r.answer, &r.resolvedNull, &r.pushNull, &r.reminded) == nil, "scan")
			all = append(all, r)
		}
		rows.Close()
		userSeq := int64(dbInt(t, h, `SELECT seq FROM users WHERE id = $1`, tn.User.ID))

		seqs := map[int64]bool{}
		pendingDB := 0
		now := h.Clock.NowMS()
		for _, r := range all {
			ctxs := fmt.Sprintf("seed %d step %d op %s ask %s", seed, step, o.name, r.id)
			must(t, contains([]string{"pending", "answered", "expired", "cancelled", "superseded", "undeliverable"}, r.status), "%s: status %q", ctxs, r.status)
			must(t, r.version >= max(1, lastVersion[r.id]), "%s: version went backwards (%d after %d)", ctxs, r.version, lastVersion[r.id])
			lastVersion[r.id] = r.version
			must(t, !seqs[r.seq], "%s: duplicate seq", ctxs)
			seqs[r.seq] = true
			must(t, r.seq <= userSeq, "%s: ask seq beyond user seq", ctxs)
			reason := ""
			if r.reason != nil {
				reason = *r.reason
			}
			if r.status == "pending" {
				must(t, r.answerNull, "%s: pending with an answer", ctxs)
				must(t, r.resolvedNull, "%s: pending but resolved", ctxs)
			} else {
				must(t, !r.resolvedNull, "%s: terminal without resolved_at", ctxs)
				ans := "<null>"
				if r.answer != nil {
					ans = *r.answer
				}
				snap := fmt.Sprintf("%s|%s|%s|%d", r.status, reason, ans, r.version)
				if was, ok := terminal[r.id]; ok {
					must(t, snap == was, "%s: terminal state changed:\n  was %s\n  now %s", ctxs, was, snap)
				} else {
					terminal[r.id] = snap
				}
				if r.status == "answered" {
					must(t, !r.answerNull, "%s: answered without an answer", ctxs)
				}
				if r.status == "expired" || r.status == "cancelled" || r.status == "superseded" {
					must(t, r.answerNull, "%s: %s with an answer", ctxs, r.status)
				}
				if r.status == "cancelled" {
					must(t, contains(core.CancelReasons, reason), "%s: reason %q", ctxs, reason)
				}
			}
			if r.status == "answered" && reason != "notified" {
				must(t, !r.pushNull, "%s: answered by a device that was never shown it", ctxs)
			}
			// a notification is replaced at most once, and only for asks that were actually shown
			replaced := len(h.Chan.Of("resolved", r.id))
			must(t, replaced <= 1, "%s: replaced %d times", ctxs, replaced)
			if r.pushNull {
				eq(t, replaced, 0, ctxs+": recall for something never pushed")
			}
			must(t, len(h.Chan.Of("requested", r.id)) <= 1, "%s: pushed more than once", ctxs)
			must(t, len(h.Chan.Of("reminded", r.id)) <= 1, "%s: reminded more than once", ctxs)
			if r.status == "pending" && !r.pushNull {
				var exp int64
				must(t, h.Pool.QueryRow(ctx, `SELECT expires_at FROM asks WHERE id = $1`, r.id).Scan(&exp) == nil, "expires_at")
				if exp > now {
					pendingDB++
				}
			}
		}
		// the API's idea of "pending" agrees with the database
		pendingAPI := len(h.API("GET", "/v1/asks?status=pending&limit=200", Req{Device: tn.Device}).List("asks"))
		eq(t, pendingAPI, pendingDB, fmt.Sprintf("seed %d step %d: device pending list disagrees", seed, step))
	}
	must(t, len(ids) > 25, "the run did not exercise much (%d asks)", len(ids))
	// A property test that only ever sees pending asks proves nothing: report what the run reached.
	counts := map[string]int{}
	rows, err := h.Pool.Query(ctx, `SELECT status, COUNT(*) FROM asks WHERE user_id = $1 GROUP BY status`, tn.User.ID)
	must(t, err == nil, "summary: %v", err)
	for rows.Next() {
		var st string
		var c int
		must(t, rows.Scan(&st, &c) == nil, "scan")
		counts[st] = c
	}
	rows.Close()
	t.Logf("seed %d: %d asks %v; pushes: %d requested, %d reminded, %d resolved", seed, len(ids), counts,
		len(h.Chan.Of("requested", "")), len(h.Chan.Of("reminded", "")), len(h.Chan.Of("resolved", "")))
	for _, st := range []string{"answered", "cancelled", "expired"} {
		must(t, counts[st] > 0, "seed %d never reached %q", seed, st)
	}
	must(t, len(h.Chan.Of("requested", "")) > 0, "seed %d: nothing was ever pushed", seed)
}
