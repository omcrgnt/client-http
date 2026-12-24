package clienthttp

import (
	"fmt"

	"github.com/omcrgnt/app"
	"github.com/omcrgnt/runner"
)

// Tagged wraps Client behind a phantom type parameter, letting one catalog
// hold several outbound HTTP clients bound to different base URLs at once.
// The org-framework's DI registry is type-unique (at most one entry per
// concrete Go type — see github.com/omcrgnt/res/unique's doc.go): two plain
// *Client catalog fields in the same resources struct collide at startup,
// no matter the distinct ecfg tag on each field — the tag only routes env
// vars into the pre-Build Config, it doesn't survive into the registry once
// both specs materialize into the same *Client type. Tagged[FirstTag] and
// Tagged[SecondTag] are distinct Go types even though structurally
// identical, so the registry holds both without collision — same trick
// client-grpc's Tagged[Tag] and srv-grpc/srv-http's Server[T] already use.
//
// Usage: define an empty tag type per named client, e.g.
//
//	type walletTag struct{}
//	Wallet *clienthttp.Tagged[walletTag] `ecfg:"WALLET"`
//
// Everything else is inherited through the embedded *Client: Deps/Inject
// (shared *HTTPClientMetrics singleton, otelhttp-wrapped transport),
// HTTPClient, BaseURL, Label, Close — see client.go for the lifecycle.
type Tagged[Tag any] struct {
	*Client
}

// TaggedConfig redefines Config as a new named (generic) type — same field
// layout (so ecfg fills Label/BaseURL identically), but a clean method set:
// Config's own Build isn't inherited, letting TaggedConfig define its own
// that returns *Tagged[Tag] instead of *Client.
type TaggedConfig[Tag any] Config

func (c *TaggedConfig[Tag]) Build() (any, error) {
	// Pointer conversion, not a value copy: TaggedConfig[Tag]'s underlying
	// type is identical to Config's, and a value copy would trip go vet's
	// copylocks check — common.Label embeds a protobuf MessageState
	// containing sync-like internals.
	built, err := (*Config)(c).Build()
	if err != nil {
		return nil, err
	}
	inner, ok := built.(*Client)
	if !ok {
		return nil, fmt.Errorf("clienthttp: unexpected resource type %T", built)
	}
	return &Tagged[Tag]{Client: inner}, nil
}

func (*Tagged[Tag]) BuildConfig() (app.Materializer, error) {
	return &TaggedConfig[Tag]{}, nil
}

// Compile-time interface checks. Deliberately no ProbeReady here, same
// reasoning as Client's own comment in client.go: ops/probe collection is
// structural, so a stub would silently enroll every Tagged slot into
// /readyz with an always-true vote.
var (
	_ app.Configurable = (*Tagged[struct{}])(nil)
	_ runner.Closer    = (*Tagged[struct{}])(nil)
)
