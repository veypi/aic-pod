package host

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/protocol"
)

type testNearbyRelay struct{ seen *protocol.NatsRequest }

func (r *testNearbyRelay) HandleNearbyNATS(_ context.Context, request protocol.NatsRequest) protocol.Response {
	r.seen = &request
	return protocol.Reply(protocol.NatsProtocol, request.Request.ID, map[string]any{"relayed": true}, nil)
}

func TestHandleNATSRelayNeverFallsBackToLocalExecution(t *testing.T) {
	c, _ := testClient(t)
	relay := &testNearbyRelay{}
	c.opts.NearbyRelay = relay
	subject, _ := protocol.NatsSubject("owner", "host_1")
	envelope := protocol.NatsRequest{
		HostID: "child_1", RelayHostID: "host_1", Subject: subject, Caller: "owner",
		Nonce: "relay-nonce", Deadline: time.Now().Add(time.Minute).UnixMilli(),
		AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(),
		Request: protocol.Request{Protocol: protocol.NatsProtocol, ID: "relay-request", Action: protocol.ActionExec,
			Exec: &protocol.ExecPayload{Script: "exit 99"}},
	}
	protocol.NatsSign("test-key", &envelope)
	raw, _ := json.Marshal(envelope)
	response := c.HandleNATS(context.Background(), subject, raw)
	if response.Error != nil || relay.seen == nil || relay.seen.HostID != "child_1" {
		t.Fatalf("relay was not dispatched to the nearby handler: response=%+v seen=%+v", response, relay.seen)
	}

	c.opts.NearbyRelay = nil
	envelope.Nonce = "relay-nonce-2"
	envelope.Request.ID = "relay-request-2"
	protocol.NatsSign("test-key", &envelope)
	raw, _ = json.Marshal(envelope)
	response = c.HandleNATS(context.Background(), subject, raw)
	if response.Error == nil || response.Error.Code != "unsupported" {
		t.Fatalf("missing nearby relay must fail closed: %+v", response)
	}
}
