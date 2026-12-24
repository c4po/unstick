package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func scrape(r *Registry) string {
	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	return rec.Body.String()
}

func TestTextFormat(t *testing.T) {
	r := New()
	c := r.Counter("jobs_total", "Jobs, by \"kind\".\nSecond line.", "kind", "result")
	c.Inc("a", "ok")
	c.Add(2, "a", "ok")
	c.Inc("b", `we"ird\value`+"\n")
	r.Gauge("depth", "Queue depth.", func(emit func(float64, ...string)) { emit(3.5) })
	h := r.Histogram("wait_seconds", "Waits.", []float64{0.1, 1}, "route")
	h.Observe(0.05, "x")
	h.Observe(0.5, "x")
	h.Observe(5, "x")
	out := scrape(r)

	for _, want := range []string{
		"# HELP jobs_total Jobs, by \"kind\".\\nSecond line.\n",
		"# TYPE jobs_total counter\n",
		`jobs_total{kind="a",result="ok"} 3` + "\n",
		`jobs_total{kind="b",result="we\"ird\\value\n"} 1` + "\n",
		"# TYPE depth gauge\ndepth 3.5\n",
		`wait_seconds_bucket{route="x",le="0.1"} 1` + "\n",
		`wait_seconds_bucket{route="x",le="1"} 2` + "\n", // cumulative
		`wait_seconds_bucket{route="x",le="+Inf"} 3` + "\n",
		`wait_seconds_sum{route="x"} 5.55` + "\n",
		`wait_seconds_count{route="x"} 3` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if got := rec(r).Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain; version=0.0.4") {
		t.Errorf("content type %q", got)
	}
}

func rec(r *Registry) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	return w
}

func TestMisuseIsLoud(t *testing.T) {
	r := New()
	c := r.Counter("x_total", "x", "a")
	mustPanic(t, "wrong number of label values", func() { c.Inc() })
	mustPanic(t, "a name registered twice", func() { r.Counter("x_total", "again") })
}

func mustPanic(t *testing.T, what string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", what)
		}
	}()
	fn()
}
