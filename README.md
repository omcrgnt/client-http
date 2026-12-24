# client-http

Outbound HTTP client for omcrgnt apps: ecfg catalog resource, one client bound
to one base URL, OpenTelemetry traces via `otelhttp`, Prometheus client
metrics via a small built-in `RoundTripper`.

Fills the gap `client-grpc` (gRPC) and `client-s3` (S3) already closed for
their transports — plain outbound REST clients (e.g. `Wallet`/`Notify` in
`bemvpgame/shop`) had neither metrics nor tracing before this package.

## Catalog

```go
import clienthttp "github.com/omcrgnt/client-http"

type catalog struct {
	Ollama *clienthttp.Client `ecfg:"OLLAMA"`
}
```

`Client` depends on the shared `*HTTPClientMetrics` singleton (registered in
`unique.Global` on import). Ops metrics actuator calls `RegisterMetrics`
before `Inject`.

Typed API wrappers are built by the app from `HTTPClient()` + `BaseURL()`,
e.g. `ollamaapi.NewClient(u, c.Ollama.HTTPClient())` in `client-ollama`.

### Several clients in one catalog

The DI registry (`res/unique`) is type-unique: two plain `*Client` fields in
the same catalog collide even with distinct `ecfg` tags. For more than one
outbound client, wrap them in `Tagged[Tag]` — a phantom-typed wrapper around
`Client` (same trick as `client-grpc`), so each slot is a distinct Go type:

```go
type walletTag struct{}
type notifyTag struct{}

type catalog struct {
	Ollama *clienthttp.Client `ecfg:"OLLAMA"` // one plain client is fine
	Wallet *clienthttp.Tagged[walletTag] `ecfg:"WALLET"`
	Notify *clienthttp.Tagged[notifyTag] `ecfg:"NOTIFY"`
}
```

`Tagged[Tag]` inherits the whole `Client` lifecycle through embedding
(`Deps`/`Inject`/`Close`, `HTTPClient()`, `BaseURL()`, `Label()`), reads the
same `WALLET_LABEL`/`WALLET_BASE_URL` environment variables, and shares the
same `*HTTPClientMetrics` singleton — metric samples are told apart by the
`client` label.

## Environment

Prefix comes from the app (`EnvPrefix`); fields below are relative to the
slot (e.g. `OLLAMA`).

| Variable | Description |
|----------|-------------|
| `OLLAMA_LABEL` | Resource label (otel attribute, metric label `client`) |
| `OLLAMA_BASE_URL` | Absolute `http(s)://` base URL (`http.v1.URL`) |

Example:

```bash
NPC_OLLAMA_LABEL=ollama
NPC_OLLAMA_BASE_URL=http://127.0.0.1:11434
```

## Lifecycle

| Hook | Role |
|------|------|
| `Build` / `BuildConfig` | Materialize from ecfg (`Label`, `BaseURL`) |
| `Deps` / `Inject` | Wire `*HTTPClientMetrics`, build `*http.Client` with instrumented transport |
| `Close` | Closes idle connections on the underlying transport directly — not via `c.HTTPClient().CloseIdleConnections()`, which cannot reach through `otelhttp.Transport` |

No `Start`: constructing a `*http.Client` opens no connection (unlike a
listening server, or a `grpc.ClientConn`'s resolver/balancer goroutines in
`client-grpc`), so `Inject` builds it directly — same reasoning `client-s3`
uses for building its AWS SDK client in `Inject` rather than a `Start` step.

No `ProbeReady` either, and deliberately not even a no-op one: `ops/probe`
collection is structural (`sdi` matches
`candidateTyp.Implements(ProbeReadiness)` over every registered resource,
not a per-instance opt-in). A stub method here would silently enroll
*every* consumer of `Client` into `/readyz` with an always-true vote, with
no way to opt out. Readiness is inherently API-specific — "what does 'up'
mean for this base URL?" — so it belongs on the wrapper that knows the
answer (e.g. `client-ollama.Client.ProbeReady` calling `Heartbeat`), the
same split `client-grpc`/`client-s3` already use between transport and
typed client.

## Telemetry

On `Inject`, the transport chain is `otelhttp.NewTransport(instrumentedTransport)`:

- `otelhttp` — client spans to the process `TracerProvider`
- `instrumentedTransport` — Prometheus `http_client_request_duration_seconds`
  (histogram, labels `client`/`method`/`status_class`) and
  `http_client_in_flight_requests` (gauge, label `client`)

Import the package so the metrics singleton exists; scrape via ops `/metrics`.

## Scope

This package only builds an instrumented `*http.Client` bound to a base URL —
it does not know request/response shapes or what "ready" means for the
wrapped API. API-specific wrappers (e.g. `client-ollama`) consume it via
`Deps`/`Inject` and add their own typed methods and, where it makes sense,
their own `ProbeReady`.
