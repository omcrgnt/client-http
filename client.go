package clienthttp

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/omcrgnt/app"
	commonv1 "github.com/omcrgnt/proto/gen/go/common/v1"
	httpv1 "github.com/omcrgnt/proto/gen/go/http/v1"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

// Config is the outbound HTTP client spec (Label, BaseURL); ecfg fills before Build.
type Config struct {
	Label   commonv1.Label
	BaseURL httpv1.URL
}

func (cfg *Config) Build() (any, error) {
	base := strings.TrimSpace(cfg.BaseURL.GetValue())
	if base == "" {
		return nil, fmt.Errorf("clienthttp: base URL is required")
	}
	return &Client{
		label:   cfg.Label.GetValue(),
		baseURL: strings.TrimRight(base, "/"),
	}, nil
}

// Client is an outbound HTTP resource: a *http.Client instrumented with
// otel tracing and Prometheus metrics, bound to one base URL.
// Catalog field: *Client (Configurable); the real http.Client is built in
// Inject once HTTPClientMetrics resolves — there is no separate Start:
// constructing a *http.Client opens no connection (unlike a listening
// server or a grpc.ClientConn's resolver/balancer goroutines), so there is
// nothing for a Start step to do.
type Client struct {
	label      string
	baseURL    string
	httpClient *http.Client
	transport  *instrumentedTransport
	metrics    *HTTPClientMetrics
}

var _ app.Configurable = (*Client)(nil)

// BuildConfig returns the config spec for materialize.
func (*Client) BuildConfig() (app.Materializer, error) {
	return &Config{}, nil
}

// Deps declares the shared HTTPClientMetrics singleton.
func (*Client) Deps() []any {
	return []any{(*HTTPClientMetrics)(nil)}
}

// Inject receives HTTPClientMetrics from SDI and builds the instrumented
// http.Client: otel tracing outermost, wrapping the Prometheus-recording
// transport (mirrors otelgrpc.NewClientHandler + prometheus interceptors in
// client-grpc, for HTTP instead of gRPC).
func (c *Client) Inject(args []any) {
	for _, arg := range args {
		if m, ok := arg.(*HTTPClientMetrics); ok {
			c.metrics = m
		}
	}
	c.transport = &instrumentedTransport{
		// Clone, not the shared http.DefaultTransport itself: each Client
		// needs its own connection pool. Sharing the global one meant one
		// Client's Close (CloseIdleConnections) severed idle connections
		// belonging to every other Client, and to any unrelated code in the
		// process using http.DefaultTransport/http.DefaultClient — confirmed
		// with a repro (server ConnState count went 1 -> 1 (reuse) -> 2
		// (forced reconnect) after an unrelated transport's Close()).
		next:    http.DefaultTransport.(*http.Transport).Clone(),
		metrics: c.metrics,
		label:   c.label,
	}
	c.httpClient = &http.Client{Transport: otelhttp.NewTransport(c.transport)}
}

// Label returns the configured resource label. No nil guard: the standard
// app flow (fill/materialize/sdi.Resolve) never hands a nil *Client to a
// consumer's Inject — only Build's output is ever registered — so a nil
// receiver here only happens by constructing *Client outside app.Run,
// which this package makes no promises about.
func (c *Client) Label() string {
	return c.label
}

// BaseURL returns the configured base URL (no trailing slash).
func (c *Client) BaseURL() string {
	return c.baseURL
}

// HTTPClient returns the instrumented client (nil before Inject).
func (c *Client) HTTPClient() *http.Client {
	return c.httpClient
}

// Close releases idle connections. Calls instrumentedTransport directly
// rather than c.httpClient.CloseIdleConnections() — that would check only
// the outer otelhttp.Transport, which never forwards the call inward (see
// instrumentedTransport.CloseIdleConnections).
func (c *Client) Close(_ context.Context) error {
	if c.transport != nil {
		c.transport.CloseIdleConnections()
	}
	return nil
}

// Deliberately no ProbeReady here. ops/probe collection is structural
// (sdi matches candidateTyp.Implements(ProbeReadiness) over every
// registered resource) — a stub method on Client would silently opt every
// consumer into /readyz with an always-true vote, with no way to opt out.
// Readiness is API-specific (what endpoint means "up"?), so it belongs on
// the API-aware wrapper (e.g. client-ollama.Client.ProbeReady calling
// Heartbeat) — same split client-grpc/client-s3 already use between the
// transport and the typed client.
