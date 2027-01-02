package host

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/veypi/aic-pod/core/nearby"
	"github.com/veypi/aic-pod/core/protocol"
)

type testNearbyRelay struct{ seen *protocol.NatsRequest }

func (r *testNearbyRelay) HandleNearbyNATS(_ context.Context, request protocol.NatsRequest) protocol.Response {
	r.seen = &request
	return protocol.Reply(protocol.ToolProtocol, request.Request.ID, map[string]any{"relayed": true}, nil)
}

func TestHandleNATSRelayNeverFallsBackToLocalExecution(t *testing.T) {
	c, _ := testClient(t)
	relay := &testNearbyRelay{}
	c.opts.NearbyRelay = relay
	subject, _ := protocol.HostToolReqSubject("owner", "host_1")
	envelope := protocol.NatsRequest{
		HostID: "child_1", RelayHostID: "host_1", Subject: subject, Caller: "owner",
		Nonce: "relay-nonce", Deadline: time.Now().Add(time.Minute).UnixMilli(),
		AuthorizationUntil: time.Now().Add(2 * time.Minute).UnixMilli(),
		Request: protocol.Request{Protocol: protocol.ToolProtocol, ID: "relay-request", Action: protocol.ActionExec,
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

type silentNearbyChannel struct{}

func (silentNearbyChannel) Exchange(context.Context, any, any) error { return nil }
func (silentNearbyChannel) Close() error                             { return nil }

func TestBuildPresenceReportsOnlyRealRelayChannels(t *testing.T) {
	c, _ := testClient(t)
	c.credVer = 7
	if _, ok := c.buildPresence()["attached"]; ok {
		t.Fatal("no relay must not report attached")
	}
	relay := &nearby.Relay{}
	c.opts.NearbyRelay = relay
	if _, ok := c.buildPresence()["attached"]; ok {
		t.Fatal("empty relay table must not report attached")
	}
	if err := relay.AttachWithCaps("child-1", silentNearbyChannel{}, &protocol.Caps{
		ClientVersion: "v2.3.4", Hostname: "Band", DeviceType: "band",
	}); err != nil {
		t.Fatal(err)
	}
	relay.SetState("never-attached", "ready")

	presence := c.buildPresence()
	for _, key := range []string{"host_id", "credential_ver", "running", "sent_at", "attached"} {
		if _, ok := presence[key]; !ok {
			t.Fatalf("presence missing %s: %+v", key, presence)
		}
	}
	items, ok := presence["attached"].([]protocol.AttachedPresence)
	if !ok || len(items) != 1 || items[0].HostID != "child-1" || items[0].State != "ready" ||
		items[0].Caps == nil || items[0].Caps.ClientVersion != "v2.3.4" || items[0].Caps.CredentialVer != 0 {
		t.Fatalf("attached presence = %+v", presence["attached"])
	}
	raw, _ := json.Marshal(presence)
	if strings.Contains(string(raw), `"credential":`) {
		t.Fatalf("parent credential must never appear in presence: %s", raw)
	}
	relay.Detach("child-1")
	if _, ok := c.buildPresence()["attached"]; ok {
		t.Fatal("detached channel must disappear from presence")
	}
}
