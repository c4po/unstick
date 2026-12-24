// Package metrics is a small registry that writes the Prometheus text exposition format (version 0.0.4). The hub exposes a handful of
// metrics; writing them out by hand keeps the dependency list short, and the format is stable and open (any collector reads it).
package metrics

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Registry holds the metrics of one process.
type Registry struct {
	mu   sync.Mutex
	list []collector
	seen map[string]bool
}

type collector interface {
	write(w io.Writer)
}

// New returns an empty registry.
func New() *Registry { return &Registry{seen: map[string]bool{}} }

func (r *Registry) add(name string, c collector) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen[name] {
		panic("metrics: " + name + " registered twice")
	}
	r.seen[name] = true
	r.list = append(r.list, c)
}

// Handler serves the registry as text.
func (r *Registry) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.mu.Lock()
		list := append([]collector(nil), r.list...)
		r.mu.Unlock()
		for _, c := range list {
			c.write(w)
		}
	})
}

// ───────────────────────── label handling ─────────────────────────

type meta struct {
	name, help, kind string
	labels           []string
}

func (m meta) header(w io.Writer) {
	fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s %s\n", m.name, escapeHelp(m.help), m.name, m.kind)
}

func escapeHelp(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(s)
}

func escapeLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

// labelString renders {a="x",b="y"} (empty when there are no labels), with extra pairs (like le) appended.
func labelString(names, values []string, extra ...string) string {
	if len(names) == 0 && len(extra) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, n := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `%s="%s"`, n, escapeLabel(values[i]))
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `%s="%s"`, extra[i], escapeLabel(extra[i+1]))
	}
	b.WriteByte('}')
	return b.String()
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

func key(values []string) string { return strings.Join(values, "\xff") }

func checkLabels(m meta, values []string) {
	if len(values) != len(m.labels) {
		panic(fmt.Sprintf("metrics: %s takes %d label values, got %d", m.name, len(m.labels), len(values)))
	}
}

// ───────────────────────── counter ─────────────────────────

// CounterVec is a counter with labels.
type CounterVec struct {
	meta
	mu sync.Mutex
	m  map[string]*series
}

type series struct {
	values []string
	v      float64
}

// Counter registers a counter.
func (r *Registry) Counter(name, help string, labels ...string) *CounterVec {
	c := &CounterVec{meta: meta{name, help, "counter", labels}, m: map[string]*series{}}
	r.add(name, c)
	return c
}

// Add adds n (must not be negative) to the series for the label values.
func (c *CounterVec) Add(n float64, values ...string) {
	checkLabels(c.meta, values)
	c.mu.Lock()
	defer c.mu.Unlock()
	k := key(values)
	s := c.m[k]
	if s == nil {
		s = &series{values: append([]string(nil), values...)}
		c.m[k] = s
	}
	s.v += n
}

// Inc adds one.
func (c *CounterVec) Inc(values ...string) { c.Add(1, values...) }

func (c *CounterVec) write(w io.Writer) {
	c.header(w)
	c.mu.Lock()
	all := make([]*series, 0, len(c.m))
	for _, s := range c.m {
		all = append(all, s)
	}
	c.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return key(all[i].values) < key(all[j].values) })
	for _, s := range all {
		fmt.Fprintf(w, "%s%s %s\n", c.name, labelString(c.labels, s.values), formatFloat(s.v))
	}
}

// ───────────────────────── gauge computed at scrape time ─────────────────────────

// GaugeFunc is a gauge whose values are computed when it is scraped.
type GaugeFunc struct {
	meta
	fn func(emit func(value float64, labelValues ...string))
}

// Gauge registers a gauge computed by fn at scrape time; fn calls emit once per series.
func (r *Registry) Gauge(name, help string, fn func(emit func(value float64, labelValues ...string)), labels ...string) {
	r.add(name, &GaugeFunc{meta: meta{name, help, "gauge", labels}, fn: fn})
}

func (g *GaugeFunc) write(w io.Writer) {
	g.header(w)
	g.fn(func(v float64, values ...string) {
		checkLabels(g.meta, values)
		fmt.Fprintf(w, "%s%s %s\n", g.name, labelString(g.labels, values), formatFloat(v))
	})
}

// ───────────────────────── histogram ─────────────────────────

// HistogramVec is a histogram with labels.
type HistogramVec struct {
	meta
	buckets []float64
	mu      sync.Mutex
	m       map[string]*histSeries
}

type histSeries struct {
	values []string
	counts []uint64 // per bucket (not cumulative); the last slot is +Inf
	sum    float64
	n      uint64
}

// Histogram registers a histogram with the given upper bounds (ascending).
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *HistogramVec {
	h := &HistogramVec{meta: meta{name, help, "histogram", labels}, buckets: buckets, m: map[string]*histSeries{}}
	r.add(name, h)
	return h
}

// Observe records one value.
func (h *HistogramVec) Observe(v float64, values ...string) {
	checkLabels(h.meta, values)
	h.mu.Lock()
	defer h.mu.Unlock()
	k := key(values)
	s := h.m[k]
	if s == nil {
		s = &histSeries{values: append([]string(nil), values...), counts: make([]uint64, len(h.buckets)+1)}
		h.m[k] = s
	}
	i := sort.SearchFloat64s(h.buckets, v) // first bucket with bound >= v
	s.counts[i]++
	s.sum += v
	s.n++
}

func (h *HistogramVec) write(w io.Writer) {
	h.header(w)
	h.mu.Lock()
	all := make([]histSeries, 0, len(h.m))
	for _, s := range h.m {
		c := *s
		c.counts = append([]uint64(nil), s.counts...)
		all = append(all, c)
	}
	h.mu.Unlock()
	sort.Slice(all, func(i, j int) bool { return key(all[i].values) < key(all[j].values) })
	for _, s := range all {
		var cum uint64
		for i, b := range h.buckets {
			cum += s.counts[i]
			fmt.Fprintf(w, "%s_bucket%s %d\n", h.name, labelString(h.labels, s.values, "le", formatFloat(b)), cum)
		}
		fmt.Fprintf(w, "%s_bucket%s %d\n", h.name, labelString(h.labels, s.values, "le", "+Inf"), s.n)
		fmt.Fprintf(w, "%s_sum%s %s\n", h.name, labelString(h.labels, s.values), formatFloat(s.sum))
		fmt.Fprintf(w, "%s_count%s %d\n", h.name, labelString(h.labels, s.values), s.n)
	}
}

// LatencyBuckets suit HTTP handlers (long-polls land in the top buckets).
var LatencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}
