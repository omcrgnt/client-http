package clienthttp

import (
	"net/http"
	"time"
)

// instrumentedTransport records Prometheus metrics for outbound requests.
// Wrapped in otelhttp.NewTransport by Client.Inject so spans and metrics both
// see the same request; otelhttp calls RoundTrip on the transport it wraps.
type instrumentedTransport struct {
	next    http.RoundTripper
	metrics *HTTPClientMetrics
	label   string
}

// CloseIdleConnections forwards to next if it supports it. Must be called
// directly (see Client.Close) — otelhttp.Transport does not implement this
// method itself and does not forward it to the RoundTripper it wraps, so
// http.Client.CloseIdleConnections() can never reach this one on its own.
func (t *instrumentedTransport) CloseIdleConnections() {
	if cc, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		cc.CloseIdleConnections()
	}
}

func (t *instrumentedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.metrics.addInFlight(t.label, 1)
	defer t.metrics.addInFlight(t.label, -1)

	start := time.Now()
	resp, err := t.next.RoundTrip(req)
	elapsed := time.Since(start).Seconds()

	code := 0
	if resp != nil {
		code = resp.StatusCode
	}
	t.metrics.observeDuration(t.label, req.Method, statusClass(code), elapsed)

	return resp, err
}
