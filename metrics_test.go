package clienthttp_test

import (
	"testing"

	clienthttp "github.com/omcrgnt/client-http"
	"github.com/prometheus/client_golang/prometheus"
)

func TestHTTPClientMetrics_RegisterMetrics(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := &clienthttp.HTTPClientMetrics{}
	if err := m.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}
	// Collectors may expose zero series until the first request; registration must not fail.
	if _, err := reg.Gather(); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPClientMetrics_RegisterMetrics_duplicateReturnsError(t *testing.T) {
	reg := prometheus.NewRegistry()
	if err := (&clienthttp.HTTPClientMetrics{}).RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}
	// Second registration into the same registry must return an error, not
	// panic — RegisterMetrics uses reg.Register, not reg.MustRegister.
	err := (&clienthttp.HTTPClientMetrics{}).RegisterMetrics(reg)
	if err == nil {
		t.Fatal("expected an error registering duplicate collectors, got nil")
	}
}

func TestHTTPClientMetrics_RegisterMetrics_secondCollectorConflict(t *testing.T) {
	reg := prometheus.NewRegistry()
	// Only the in_flight name collides; duration must register fine first,
	// distinguishing this from the duration-collides-first case above.
	conflict := prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "http_client",
		Name:      "in_flight_requests",
		Help:      "pre-existing collector under the same name",
	})
	if err := reg.Register(conflict); err != nil {
		t.Fatal(err)
	}

	err := (&clienthttp.HTTPClientMetrics{}).RegisterMetrics(reg)
	if err == nil {
		t.Fatal("expected an error registering the conflicting in_flight collector, got nil")
	}
}
