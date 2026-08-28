package clienthttp

import (
	"strconv"

	"github.com/omcrgnt/res/unique"
	"github.com/prometheus/client_golang/prometheus"
)

// HTTPClientMetrics is a singleton pool resource: shared Prometheus collectors
// for all client-http clients. RegisterMetrics matches ops metrics duck-typing
// (github.com/omcrgnt/ops/metrics.MetricsContributor; no ops import here).
type HTTPClientMetrics struct {
	duration *prometheus.HistogramVec
	inFlight *prometheus.GaugeVec
}

func (m *HTTPClientMetrics) RegisterMetrics(reg *prometheus.Registry) error {
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "http_client",
		Name:      "request_duration_seconds",
		Help:      "Outbound HTTP request duration in seconds.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"client", "method", "status_class"})
	if err := reg.Register(duration); err != nil {
		return err
	}

	inFlight := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "http_client",
		Name:      "in_flight_requests",
		Help:      "Outbound HTTP requests currently in flight.",
	}, []string{"client"})
	if err := reg.Register(inFlight); err != nil {
		return err
	}

	m.duration = duration
	m.inFlight = inFlight
	return nil
}

func (m *HTTPClientMetrics) observeDuration(client, method, statusClass string, seconds float64) {
	if m.duration == nil {
		return
	}
	m.duration.WithLabelValues(client, method, statusClass).Observe(seconds)
}

func (m *HTTPClientMetrics) addInFlight(client string, delta int) {
	if m.inFlight == nil {
		return
	}
	m.inFlight.WithLabelValues(client).Add(float64(delta))
}

// statusClass buckets an HTTP status code as "2xx", "4xx", etc.; any
// non-positive code (including 0 for "no response") buckets as "err".
func statusClass(code int) string {
	if code <= 0 {
		return "err"
	}
	return strconv.Itoa(code/100) + "xx"
}

func init() {
	unique.MustAddFixed(&HTTPClientMetrics{})
}
