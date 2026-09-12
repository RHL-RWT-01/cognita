package metrics

import (
	"strings"
	"testing"
)

func render(r *Registry) string {
	var b strings.Builder
	r.WriteProm(&b)
	return b.String()
}

func TestCounterExposition(t *testing.T) {
	r := New()
	c := r.NewCounter("cognita_http_requests_total", "help text", "method", "status")
	c.Inc("GET", "200")
	c.Inc("GET", "200")
	c.Add(3, "POST", "500")

	out := render(r)
	for _, want := range []string{
		"# HELP cognita_http_requests_total help text",
		"# TYPE cognita_http_requests_total counter",
		`cognita_http_requests_total{method="GET",status="200"} 2`,
		`cognita_http_requests_total{method="POST",status="500"} 3`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n---\n%s", want, out)
		}
	}
}

func TestHistogramExposition(t *testing.T) {
	r := New()
	h := r.NewHistogram("cognita_parse_duration_seconds", "help", []float64{0.1, 1}, "format")
	h.Observe(0.05, "pdf") // <= 0.1
	h.Observe(0.5, "pdf")  // <= 1
	h.Observe(2.0, "pdf")  // +Inf only

	out := render(r)
	for _, want := range []string{
		"# TYPE cognita_parse_duration_seconds histogram",
		`cognita_parse_duration_seconds_bucket{format="pdf",le="0.1"} 1`,
		`cognita_parse_duration_seconds_bucket{format="pdf",le="1"} 2`,
		`cognita_parse_duration_seconds_bucket{format="pdf",le="+Inf"} 3`,
		`cognita_parse_duration_seconds_count{format="pdf"} 3`,
		`cognita_parse_duration_seconds_sum{format="pdf"} 2.55`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n---\n%s", want, out)
		}
	}
}

func TestLabelValuesAreEscaped(t *testing.T) {
	r := New()
	c := r.NewCounter("cognita_test_total", "help", "route")
	c.Inc(`a"b\c`)
	out := render(r)
	if !strings.Contains(out, `route="a\"b\\c"`) {
		t.Errorf("label not escaped: %s", out)
	}
}

func TestNoLabelsOmitsBraces(t *testing.T) {
	r := New()
	c := r.NewCounter("cognita_up", "help")
	c.Inc()
	out := render(r)
	if !strings.Contains(out, "cognita_up 1") || strings.Contains(out, "cognita_up{") {
		t.Errorf("expected unlabeled series, got: %s", out)
	}
}
