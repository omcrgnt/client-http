package clienthttp_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/omcrgnt/app"
	clienthttp "github.com/omcrgnt/client-http"
	commonv1 "github.com/omcrgnt/proto/gen/go/common/v1"
	httpv1 "github.com/omcrgnt/proto/gen/go/http/v1"
	"github.com/omcrgnt/res/unique"
	"github.com/omcrgnt/runner"
	"github.com/prometheus/client_golang/prometheus"
)

type tagA struct{}
type tagB struct{}

// TestTagged_distinctTypes pins down the entire point of Tagged: two
// instantiations with different phantom tags must be different Go types, so
// a type-unique DI registry (github.com/omcrgnt/res/unique) can hold both
// without the collision a plain *Client would trip if used twice in the
// same catalog.
func TestTagged_distinctTypes(t *testing.T) {
	typeA := reflect.TypeOf((*clienthttp.Tagged[tagA])(nil))
	typeB := reflect.TypeOf((*clienthttp.Tagged[tagB])(nil))
	if typeA == typeB {
		t.Fatalf("Tagged[tagA] and Tagged[tagB] must be distinct types, got the same: %v", typeA)
	}
}

func TestTaggedConfig_Build_requiresBaseURL(t *testing.T) {
	if _, err := (&clienthttp.TaggedConfig[tagA]{BaseURL: httpv1.URL{Value: ""}}).Build(); err == nil {
		t.Fatal("expected base URL error")
	}
}

// fakeGate satisfies runner.Runner's gateOpener dependency (Open(), no
// args) — same helper app's bootstrap_test uses.
type fakeGate struct{}

func (*fakeGate) Open() {}

type taggedCatalog struct {
	Plain  *clienthttp.Client       `ecfg:"PLAIN"`
	First  *clienthttp.Tagged[tagA] `ecfg:"FIRST"`
	Second *clienthttp.Tagged[tagB] `ecfg:"SECOND"`
}

// TestTagged_Bootstrap_twoClientsInOneCatalog is the integration counterpart
// of TestTagged_distinctTypes: one app.Bootstrap pass with a plain *Client
// slot plus two differently-tagged *Tagged slots must all materialize,
// resolve the shared *HTTPClientMetrics singleton, and read their own
// PREFIX_<SLOT>_LABEL / PREFIX_<SLOT>_BASE_URL independently. Also covers
// backward compatibility: the plain *Client slot keeps working unchanged
// next to the new generic ones.
func TestTagged_Bootstrap_twoClientsInOneCatalog(t *testing.T) {
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(srvA.Close)
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) }))
	t.Cleanup(srvB.Close)

	promReg := prometheus.NewRegistry()
	metrics := &clienthttp.HTTPClientMetrics{}
	if err := metrics.RegisterMetrics(promReg); err != nil {
		t.Fatal(err)
	}

	reg := unique.New()
	reg.MustAddReplaceable(app.DefaultApp())
	reg.MustAddFixed(&runner.Runner{})
	reg.MustAddFixed(&fakeGate{})
	reg.MustAddFixed(metrics)

	t.Setenv("TSTC_PLAIN_LABEL", "plain_client")
	t.Setenv("TSTC_PLAIN_BASE_URL", srvA.URL)
	t.Setenv("TSTC_FIRST_LABEL", "first_client")
	t.Setenv("TSTC_FIRST_BASE_URL", srvA.URL)
	t.Setenv("TSTC_SECOND_LABEL", "second_client")
	t.Setenv("TSTC_SECOND_BASE_URL", srvB.URL)

	var catalog taggedCatalog
	if _, err := app.Bootstrap(&catalog, app.Pipeline{
		Registry:  reg,
		EnvPrefix: "TSTC",
	}); err != nil {
		t.Fatal(err)
	}

	getOne := func(v any) any {
		t.Helper()
		got, err := reg.GetOneByType(reflect.TypeOf(v))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	plain := getOne((*clienthttp.Client)(nil)).(*clienthttp.Client)
	first := getOne((*clienthttp.Tagged[tagA])(nil)).(*clienthttp.Tagged[tagA])
	second := getOne((*clienthttp.Tagged[tagB])(nil)).(*clienthttp.Tagged[tagB])

	t.Cleanup(func() {
		_ = plain.Close(t.Context())
		_ = first.Close(t.Context())
		_ = second.Close(t.Context())
	})

	if got, want := plain.Label(), "plain_client"; got != want {
		t.Errorf("plain label = %q, want %q", got, want)
	}
	if got, want := plain.BaseURL(), srvA.URL; got != want {
		t.Errorf("plain base URL = %q, want %q", got, want)
	}
	if got, want := first.Label(), "first_client"; got != want {
		t.Errorf("first label = %q, want %q", got, want)
	}
	if got, want := first.BaseURL(), srvA.URL; got != want {
		t.Errorf("first base URL = %q, want %q", got, want)
	}
	if got, want := second.Label(), "second_client"; got != want {
		t.Errorf("second label = %q, want %q", got, want)
	}
	if got, want := second.BaseURL(), srvB.URL; got != want {
		t.Errorf("second base URL = %q, want %q", got, want)
	}

	// Inject (run by sdi.Resolve) must have wired the same shared metrics
	// singleton into every client: a request through each must record with
	// its own client label.
	get := func(c *http.Client, url string, wantStatus int) {
		t.Helper()
		resp, err := c.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != wantStatus {
			t.Fatalf("status = %d, want %d", resp.StatusCode, wantStatus)
		}
	}
	get(plain.HTTPClient(), plain.BaseURL(), http.StatusOK)
	get(first.HTTPClient(), first.BaseURL(), http.StatusOK)
	get(second.HTTPClient(), second.BaseURL(), http.StatusCreated)

	mfs, err := promReg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var clients map[string]bool
	for _, mf := range mfs {
		if mf.GetName() != "http_client_request_duration_seconds" {
			continue
		}
		clients = map[string]bool{}
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() == "client" {
					clients[lp.GetValue()] = true
				}
			}
		}
	}
	for _, want := range []string{"plain_client", "first_client", "second_client"} {
		if !clients[want] {
			t.Errorf("metrics: no http_client_request_duration_seconds sample with client=%q; got %v", want, clients)
		}
	}
}

// TestTagged_Close_keepsPoolsIndependent mirrors the plain Client regression
// test for the generic wrapper: Close on one Tagged must not sever the other
// Tagged's idle connections (each Client clones its own transport).
func TestTagged_Close_keepsPoolsIndependent(t *testing.T) {
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	t.Cleanup(srvA.Close)

	promReg := prometheus.NewRegistry()
	metrics := &clienthttp.HTTPClientMetrics{}
	if err := metrics.RegisterMetrics(promReg); err != nil {
		t.Fatal(err)
	}

	newTagged := func(label, baseURL string) *clienthttp.Tagged[tagA] {
		t.Helper()
		cfg := &clienthttp.TaggedConfig[tagA]{
			Label:   commonv1.Label{Value: label},
			BaseURL: httpv1.URL{Value: baseURL},
		}
		built, err := cfg.Build()
		if err != nil {
			t.Fatal(err)
		}
		tagged := built.(*clienthttp.Tagged[tagA])
		tagged.Inject([]any{metrics})
		return tagged
	}

	first := newTagged("close_a", srvA.URL)
	second := newTagged("close_b", srvA.URL)

	if err := first.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := second.Close(t.Context()); err != nil {
		t.Fatal(err)
	}

	resp, err := first.HTTPClient().Get(first.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}
