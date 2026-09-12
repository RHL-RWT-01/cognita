// Package metrics is a tiny, dependency-free metrics registry that exposes
// counters and histograms in the Prometheus text exposition format. It exists
// so the server can be observed without pulling in a metrics client library,
// keeping the engine's zero-dependency posture.
package metrics

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Registry holds the process's metrics.
type Registry struct {
	mu       sync.Mutex
	counters []*Counter
	histos   []*Histogram
}

// New returns an empty registry.
func New() *Registry { return &Registry{} }

// NewCounter registers a labeled counter. labelNames fixes the label set.
func (r *Registry) NewCounter(name, help string, labelNames ...string) *Counter {
	c := &Counter{name: name, help: help, labelNames: labelNames, series: map[string]float64{}}
	r.mu.Lock()
	r.counters = append(r.counters, c)
	r.mu.Unlock()
	return c
}

// NewHistogram registers a labeled histogram with the given upper-bound
// buckets (seconds, typically). +Inf is appended automatically.
func (r *Registry) NewHistogram(name, help string, buckets []float64, labelNames ...string) *Histogram {
	h := &Histogram{name: name, help: help, labelNames: labelNames, buckets: buckets, series: map[string]*histSeries{}}
	r.mu.Lock()
	r.histos = append(r.histos, h)
	r.mu.Unlock()
	return h
}

// WriteProm writes all metrics in Prometheus text exposition format.
func (r *Registry) WriteProm(w io.Writer) {
	r.mu.Lock()
	counters := append([]*Counter(nil), r.counters...)
	histos := append([]*Histogram(nil), r.histos...)
	r.mu.Unlock()
	for _, c := range counters {
		c.write(w)
	}
	for _, h := range histos {
		h.write(w)
	}
}

// Counter is a monotonically increasing labeled counter.
type Counter struct {
	name, help string
	labelNames []string
	mu         sync.Mutex
	series     map[string]float64
}

// Add increments the series identified by the given label values (which must
// align, in order, with the counter's label names) by delta.
func (c *Counter) Add(delta float64, labelValues ...string) {
	key := strings.Join(labelValues, "\x00")
	c.mu.Lock()
	c.series[key] += delta
	c.mu.Unlock()
}

// Inc adds 1 to the series for the given label values.
func (c *Counter) Inc(labelValues ...string) { c.Add(1, labelValues...) }

func (c *Counter) write(w io.Writer) {
	writeHeader(w, c.name, c.help, "counter")
	c.mu.Lock()
	keys := sortedKeys(c.series)
	for _, k := range keys {
		io.WriteString(w, c.name)
		io.WriteString(w, labelSet(c.labelNames, splitKey(k)))
		io.WriteString(w, " ")
		io.WriteString(w, strconv.FormatFloat(c.series[k], 'g', -1, 64))
		io.WriteString(w, "\n")
	}
	c.mu.Unlock()
}

// Histogram observes values into cumulative buckets.
type Histogram struct {
	name, help string
	labelNames []string
	buckets    []float64
	mu         sync.Mutex
	series     map[string]*histSeries
}

type histSeries struct {
	counts []uint64 // per-bucket (non-cumulative); last is +Inf
	sum    float64
	count  uint64
}

// Observe records one value for the given label values.
func (h *Histogram) Observe(v float64, labelValues ...string) {
	key := strings.Join(labelValues, "\x00")
	h.mu.Lock()
	s := h.series[key]
	if s == nil {
		s = &histSeries{counts: make([]uint64, len(h.buckets)+1)}
		h.series[key] = s
	}
	placed := false
	for i, b := range h.buckets {
		if v <= b {
			s.counts[i]++
			placed = true
			break
		}
	}
	if !placed {
		s.counts[len(h.buckets)]++ // +Inf bucket
	}
	s.sum += v
	s.count++
	h.mu.Unlock()
}

func (h *Histogram) write(w io.Writer) {
	writeHeader(w, h.name, h.help, "histogram")
	h.mu.Lock()
	keys := sortedKeys2(h.series)
	for _, k := range keys {
		s := h.series[k]
		vals := splitKey(k)
		var cumulative uint64
		for i, b := range h.buckets {
			cumulative += s.counts[i]
			io.WriteString(w, h.name+"_bucket")
			io.WriteString(w, labelSet(append(h.labelNames, "le"), append(append([]string(nil), vals...), strconv.FormatFloat(b, 'g', -1, 64))))
			io.WriteString(w, " "+strconv.FormatUint(cumulative, 10)+"\n")
		}
		cumulative += s.counts[len(h.buckets)]
		io.WriteString(w, h.name+"_bucket")
		io.WriteString(w, labelSet(append(h.labelNames, "le"), append(append([]string(nil), vals...), "+Inf")))
		io.WriteString(w, " "+strconv.FormatUint(cumulative, 10)+"\n")
		io.WriteString(w, h.name+"_sum"+labelSet(h.labelNames, vals)+" "+strconv.FormatFloat(s.sum, 'g', -1, 64)+"\n")
		io.WriteString(w, h.name+"_count"+labelSet(h.labelNames, vals)+" "+strconv.FormatUint(s.count, 10)+"\n")
	}
	h.mu.Unlock()
}

// --- helpers ---

func writeHeader(w io.Writer, name, help, typ string) {
	io.WriteString(w, "# HELP "+name+" "+help+"\n")
	io.WriteString(w, "# TYPE "+name+" "+typ+"\n")
}

func splitKey(k string) []string {
	if k == "" {
		return nil
	}
	return strings.Split(k, "\x00")
}

func labelSet(names, values []string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("{")
	for i, n := range names {
		if i > 0 {
			b.WriteString(",")
		}
		v := ""
		if i < len(values) {
			v = values[i]
		}
		b.WriteString(n)
		b.WriteString(`="`)
		b.WriteString(escapeLabel(v))
		b.WriteString(`"`)
	}
	b.WriteString("}")
	return b.String()
}

func escapeLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return v
}

func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sortedKeys2(m map[string]*histSeries) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
