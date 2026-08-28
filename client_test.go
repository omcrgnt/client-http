package clienthttp_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	clienthttp "github.com/omcrgnt/client-http"
	commonv1 "github.com/omcrgnt/proto/gen/go/common/v1"
	httpv1 "github.com/omcrgnt/proto/gen/go/http/v1"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestClient_Close_doesNotAffectOtherClients(t *testing.T) {
	// Regression: Inject used to hand every Client the shared
	// http.DefaultTransport as its innermost RoundTripper. Close on one
	// Client (CloseIdleConnections) would then sever idle connections
	// belonging to every other Client in the process, since they all
	// pooled through the same *http.Transport.
	reg := prometheus.NewRegistry()
	metrics := &clienthttp.HTTPClientMetrics{}
	if err := metrics.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}

	var newConnsA int32
	srvA := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	// Config.ConnState must be set before Start: the server's Serve loop
	// reads it concurrently once running (data race under -race otherwise).
	srvA.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			atomic.AddInt32(&newConnsA, 1)
		}
	}
	srvA.Start()
	t.Cleanup(srvA.Close)

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(srvB.Close)

	newClient := func(label, baseURL string) *clienthttp.Client {
		built, err := (&clienthttp.Config{
			Label:   commonv1.Label{Value: label},
			BaseURL: httpv1.URL{Value: baseURL},
		}).Build()
		if err != nil {
			t.Fatal(err)
		}
		c := built.(*clienthttp.Client)
		c.Inject([]any{metrics})
		return c
	}

	clientA := newClient("client_a", srvA.URL)
	t.Cleanup(func() { _ = clientA.Close(context.Background()) })
	clientB := newClient("client_b", srvB.URL)

	get := func(c *clienthttp.Client) {
		resp, err := c.HTTPClient().Get(c.BaseURL())
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}

	get(clientA)
	get(clientA) // keep-alive reuse expected: still 1 new conn
	if got := atomic.LoadInt32(&newConnsA); got != 1 {
		t.Fatalf("new conns to A after 2 warmup requests = %d, want 1", got)
	}

	// clientB never talked to srvA. Closing it must not touch A's pool.
	if err := clientB.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	get(clientA)
	if got := atomic.LoadInt32(&newConnsA); got != 1 {
		t.Fatalf("new conns to A after unrelated clientB.Close() = %d, want 1 (A's pooled connection was severed by a different Client's Close)", got)
	}
}

func TestClient_BuildConfig(t *testing.T) {
	spec, err := (&clienthttp.Client{}).BuildConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := spec.(*clienthttp.Config); !ok {
		t.Fatalf("BuildConfig() = %T, want *clienthttp.Config", spec)
	}
}

func TestConfig_Build_requiresBaseURL(t *testing.T) {
	if _, err := (&clienthttp.Config{BaseURL: httpv1.URL{Value: ""}}).Build(); err == nil {
		t.Fatal("expected base URL error")
	}
}

func TestConfig_Build_Inject_integration(t *testing.T) {
	spanExporter := tracetest.NewInMemoryExporter()
	tp := trace.NewTracerProvider(trace.WithSyncer(spanExporter))
	otel.SetTracerProvider(tp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	reg := prometheus.NewRegistry()
	metrics := &clienthttp.HTTPClientMetrics{}
	if err := metrics.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}

	cfg := clienthttp.Config{
		Label:   commonv1.Label{Value: "test_client"},
		BaseURL: httpv1.URL{Value: srv.URL + "/"},
	}
	built, err := cfg.Build()
	if err != nil {
		t.Fatal(err)
	}
	c := built.(*clienthttp.Client)
	if c.BaseURL() != srv.URL {
		t.Fatalf("base URL = %q, want %q (no trailing slash)", c.BaseURL(), srv.URL)
	}
	if c.Label() != "test_client" {
		t.Fatalf("label = %q", c.Label())
	}

	deps := c.Deps()
	if got, want := reflect.TypeOf(deps[0]), reflect.TypeOf((*clienthttp.HTTPClientMetrics)(nil)); got != want {
		t.Fatalf("Deps()[0] type = %v, want %v", got, want)
	}

	c.Inject([]any{metrics})
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	resp, err := c.HTTPClient().Get(c.BaseURL() + "/ping")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, mf := range mfs {
		names = append(names, mf.GetName())
	}
	joined := strings.Join(names, "\n")
	if !strings.Contains(joined, "http_client_request_duration_seconds") {
		t.Errorf("metrics: missing http_client_request_duration_seconds\n%s", joined)
	}
	if !strings.Contains(joined, "http_client_in_flight_requests") {
		t.Errorf("metrics: missing http_client_in_flight_requests\n%s", joined)
	}

	if err := tp.ForceFlush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(spanExporter.GetSpans()) == 0 {
		t.Fatal("expected otel client spans")
	}
}
