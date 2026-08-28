package clienthttp

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestStatusClass(t *testing.T) {
	cases := map[int]string{
		200: "2xx",
		201: "2xx",
		404: "4xx",
		500: "5xx",
		0:   "err",
		-1:  "err",
	}
	for code, want := range cases {
		if got := statusClass(code); got != want {
			t.Errorf("statusClass(%d) = %q, want %q", code, got, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestInstrumentedTransport_RoundTrip(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := &HTTPClientMetrics{}
	if err := m.RegisterMetrics(reg); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		next       roundTripFunc
		wantErr    bool
		wantStatus string
	}{
		{
			name: "success",
			next: func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK}, nil
			},
			wantStatus: "2xx",
		},
		{
			name: "server error",
			next: func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusInternalServerError}, nil
			},
			wantStatus: "5xx",
		},
		{
			name: "transport error, no response",
			next: func(r *http.Request) (*http.Response, error) {
				return nil, errors.New("dial refused")
			},
			wantErr:    true,
			wantStatus: "err",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			transport := &instrumentedTransport{next: tc.next, metrics: m, label: "t_" + tc.name}
			req, err := http.NewRequest(http.MethodGet, "http://example.invalid/", nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = transport.RoundTrip(req)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}

			mfs, err := reg.Gather()
			if err != nil {
				t.Fatal(err)
			}
			if !metricFamiliesContain(mfs, "http_client_request_duration_seconds") {
				t.Fatal("missing http_client_request_duration_seconds series")
			}
		})
	}
}

func TestHTTPClientMetrics_observeAndAddInFlight_nilGuard(t *testing.T) {
	// Zero-value HTTPClientMetrics: RegisterMetrics was never called, so
	// duration/inFlight are nil. Must no-op, not panic — this is the state
	// a *Client would be in if wired with a metrics singleton that failed
	// to register (ops surfaces that failure separately; the client itself
	// must stay safe to use).
	m := &HTTPClientMetrics{}
	m.observeDuration("t", "GET", "2xx", 0.01) // must not panic
	m.addInFlight("t", 1)                      // must not panic
}

func metricFamiliesContain(mfs []*dto.MetricFamily, name string) bool {
	for _, mf := range mfs {
		if mf.GetName() == name {
			return true
		}
	}
	return false
}

// spyCloser is a RoundTripper that also implements CloseIdleConnections,
// like the real *http.Transport does.
type spyCloser struct {
	roundTripFunc
	closed bool
}

func (s *spyCloser) CloseIdleConnections() { s.closed = true }

func TestInstrumentedTransport_CloseIdleConnections(t *testing.T) {
	t.Run("forwards when next supports it", func(t *testing.T) {
		spy := &spyCloser{roundTripFunc: func(*http.Request) (*http.Response, error) { return nil, nil }}
		tr := &instrumentedTransport{next: spy}
		tr.CloseIdleConnections()
		if !spy.closed {
			t.Fatal("expected CloseIdleConnections to be forwarded to next")
		}
	})

	t.Run("no-op when next does not support it", func(t *testing.T) {
		next := roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, nil })
		tr := &instrumentedTransport{next: next}
		tr.CloseIdleConnections() // must not panic
	})
}

func TestClient_Close(t *testing.T) {
	t.Run("reaches the underlying transport, not just http.Client", func(t *testing.T) {
		// Regression test: c.httpClient.CloseIdleConnections() alone cannot
		// reach this, because otelhttp.Transport (the outer layer) does not
		// implement or forward CloseIdleConnections. Close must call
		// c.transport directly.
		spy := &spyCloser{roundTripFunc: func(*http.Request) (*http.Response, error) { return nil, nil }}
		c := &Client{transport: &instrumentedTransport{next: spy}}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !spy.closed {
			t.Fatal("Close() did not reach the underlying transport's CloseIdleConnections")
		}
	})

	t.Run("nil transport is a no-op, not a panic", func(t *testing.T) {
		c := &Client{}
		if err := c.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}
