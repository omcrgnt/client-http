# client-http — developer guide

Status: draft. Generated for org-wide developer automation; review before converting the PR.

## Purpose

Outbound HTTP client built as an ecfg catalog resource: one client per base URL, instrumented with OpenTelemetry tracing and Prometheus metrics via a built-in RoundTripper. The client is constructed in `Inject` (no `Start`/`StandBy` — construction does not open connections).

## Core types

| Entity | Role |
| --- | --- |
| `Config` | catalog config (`Label`, `BaseURL`); `Build()` returns `*Client` |
| `Client` | outbound client: `HTTPClient()`, `BaseURL()`, `Label()`, `Close(ctx)` |
| `HTTPClientMetrics` | singleton: registers `http_client_request_duration_seconds` and `http_client_in_flight_requests`; `RegisterMetrics(reg)` |
| `Tagged[Tag]` / `TaggedConfig[Tag]` | phantom-typed wrapper for multiple clients; `TaggedConfig` has its own `Build()` → `*Tagged[Tag]` |
| `instrumentedTransport` | internal RoundTripper: Prometheus recording; wrapped by `otelhttp.NewTransport` in `Inject` (otel outside, metrics inside) |

## Usage

Declare a client in the catalog with an ecfg tag:

```go
type Catalog struct {
    Ollama *clienthttp.Client `ecfg:"OLLAMA"`
}
```

Environment variables follow `<ENVPREFIX>_<SLOT>_LABEL` / `<ENVPREFIX>_<SLOT>_BASE_URL`, where `<SLOT>` is the field's ecfg tag and `<ENVPREFIX>` is the app's `EnvPrefix` (omitted when unset):

```bash
# prefix depends on app's EnvPrefix (here omitted)
OLLAMA_LABEL=my-ollama
OLLAMA_BASE_URL=http://localhost:11434
```

Obtain the client and use it in wrappers:

```go
func (s *Service) Deps() []any {
    return []any{(*clienthttp.Client)(nil)}
}

func (s *Service) Inject(args []any) {
    client := args[0].(*clienthttp.Client)
    s.httpClient = client.HTTPClient()
    s.baseURL = client.BaseURL()
}
```

For multiple clients, use `Tagged[Tag]`:

```go
type OllamaTag struct{}
type OpenAITag struct{}

type Catalog struct {
    Ollama *clienthttp.Tagged[OllamaTag] `ecfg:"OLLAMA"`
    OpenAI *clienthttp.Tagged[OpenAITag] `ecfg:"OPENAI"`
}

func (s *Service) Deps() []any {
    return []any{(*clienthttp.Tagged[OllamaTag])(nil), (*clienthttp.Tagged[OpenAITag])(nil)}
}
```

## Rules

1. Declare one client per base URL in the catalog; set `Label` and `BaseURL` via ecfg environment variables.
2. Use `Tagged[Tag]` with a phantom type when your application requires multiple clients.
3. The metrics singleton is registered automatically by `init()` on package import.
4. Call `Close(ctx)` through `runner.Closer` to clean up idle connections from this client's transport.
5. Readiness: ops assembles readiness structurally; the client delegates it to the API wrapper.

## Integration

- Implements `app.Configurable` (`BuildConfig()`, `Deps()`, `Inject(args []any)`).
- Uses `sdi` for dependency injection: `Deps()` returns `(*HTTPClientMetrics)(nil)`; `Inject` receives the singleton.
- Implements `runner.Closer` for lifecycle management.
- Relies on `res/unique` for type-based registration; two untagged `*Client` instances conflict.
- Direct dependencies from `go.mod`: `omcrgnt/app`, `omcrgnt/proto/gen/go`, `omcrgnt/res`, `omcrgnt/runner`, `prometheus/client_golang`, `otelhttp`, `otel` (test-only: `prometheus/client_model`, `otel/sdk`).
