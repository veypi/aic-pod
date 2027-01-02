package host

import (
	"context"
	"testing"

	"github.com/veypi/aic-pod/core/protocol"
)

func TestSessionBearerFallsBackToNatsToken(t *testing.T) {
	nt := func(context.Context) (string, error) { return "access-from-nats", nil }
	bt := func(context.Context) (string, error) { return "explicit-bearer", nil }

	c := New(Options{
		Session: &SessionAuth{HostID: protocol.NewID("h_"), UID: protocol.NewID("u_"), NatsToken: nt},
	})
	t.Cleanup(func() { _ = c.Close() })
	tok, err := c.bearerToken(context.Background())
	if err != nil || tok != "access-from-nats" {
		t.Fatalf("nil Session.Bearer must fall back to NatsToken, got %q err=%v", tok, err)
	}

	c.bearerFn = bt
	tok, err = c.bearerToken(context.Background())
	if err != nil || tok != "explicit-bearer" {
		t.Fatalf("explicit Bearer must take precedence, got %q err=%v", tok, err)
	}
}
