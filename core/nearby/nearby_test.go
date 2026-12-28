package nearby

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/veypi/aic-pod/core/protocol"
)

type fakeTransport struct{ channel *fakeChannel }

func (f fakeTransport) Scan(context.Context) (<-chan Device, error) {
	ch := make(chan Device, 1)
	ch <- Device{DiscoveryID: "ble-1", Transport: "ble", DeviceUUID: "watch-uuid"}
	close(ch)
	return ch, nil
}
func (f fakeTransport) Open(context.Context, Device) (Channel, error) { return f.channel, nil }

type fakeChannel struct {
	ops       []string
	closed    bool
	lastApply map[string]any
}

func (f *fakeChannel) Close() error { f.closed = true; return nil }
func (f *fakeChannel) Exchange(_ context.Context, request any, response any) error {
	raw, _ := json.Marshal(request)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	op, _ := body["op"].(string)
	f.ops = append(f.ops, op)
	var value any
	switch op {
	case "hello":
		value = Hello{Protocol: protocol.NearbyProtocol, DeviceUUID: "watch-uuid",
			ClientName: "Watch", ClientType: "app", ClientOS: "watchos"}
	case "apply":
		f.lastApply = body
		value = map[string]any{"ok": true}
	case "relay":
		var envelope protocol.NatsRequest
		encoded, _ := json.Marshal(body["nats_request"])
		_ = json.Unmarshal(encoded, &envelope)
		value = protocol.Reply(protocol.NatsProtocol, envelope.Request.ID, map[string]any{"relay": true}, nil)
	default:
		return errors.New("unknown operation")
	}
	encoded, _ := json.Marshal(value)
	return json.Unmarshal(encoded, response)
}

type fakePlatform struct{ request EnsureRequest }

func (f *fakePlatform) EnsureDevice(_ context.Context, req EnsureRequest) (*DeviceConnection, error) {
	f.request = req
	credential := "child-host.credential"
	if req.ParentHostID != "" {
		credential = ""
	}
	return &DeviceConnection{HostID: "child-host", HostRef: "0002", UID: "owner", Credential: credential}, nil
}

func TestDirectConfigurationUsesUnifiedEnsureAndOneChannel(t *testing.T) {
	channel := &fakeChannel{}
	platform := &fakePlatform{}
	service := Service{Transport: fakeTransport{channel: channel}, Platform: platform}
	configured, err := service.Configure(context.Background(), Device{Transport: "ble", DeviceUUID: "watch-uuid"}, ConfigureRequest{
		Mode: protocol.NearbyOperationDirect, LifetimeSeconds: 3600, ServerOrigin: "https://example.com",
		Network: &NetworkConfig{SSID: "wifi", Password: "secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if configured.Credential == "" || !channel.closed {
		t.Fatalf("direct configuration did not finish and close: %+v closed=%v", configured, channel.closed)
	}
	if !reflect.DeepEqual(channel.ops, []string{"hello", "apply"}) {
		t.Fatalf("operations = %v", channel.ops)
	}
	if platform.request.LifetimeSeconds != 3600 || platform.request.Credential != "" || platform.request.ParentHostID != "" {
		t.Fatalf("unexpected unified ensure request: %+v", platform.request)
	}
	if channel.lastApply["credential"] != configured.Credential || channel.lastApply["server_origin"] != "https://example.com" {
		t.Fatalf("apply did not receive platform configuration: %v", channel.lastApply)
	}
}

func TestHTTPPlatformUsesUnifiedEnsureWithSitePath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/api/nc/ensure" || r.Header.Get("Origin") != "http://"+r.Host ||
			r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("unexpected request: path=%q origin=%q auth=%q", r.URL.Path, r.Header.Get("Origin"), r.Header.Get("Authorization"))
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"host_id":"h1","uid":"u1","credential":"h1.credential"}`))
	}))
	defer server.Close()
	platform := HTTPPlatform{Origin: server.URL + "/prefix", AccessToken: func(context.Context) (string, error) { return "token", nil }}
	connection, err := platform.EnsureDevice(context.Background(), EnsureRequest{DeviceUUID: "device-1", LifetimeSeconds: 60})
	if err != nil || connection.HostID != "h1" {
		t.Fatalf("HTTP platform: %+v %v", connection, err)
	}
}

func TestAttachedConfigurationUsesEnsureAndKeepsChannelForRelay(t *testing.T) {
	channel := &fakeChannel{}
	relay := &Relay{}
	platform := &fakePlatform{}
	service := Service{Transport: fakeTransport{channel: channel}, Platform: platform, Relay: relay}
	configured, err := service.Configure(context.Background(), Device{Transport: "ble"}, ConfigureRequest{
		Mode: protocol.NearbyOperationAttached, ParentHostID: "parent-host", ServerOrigin: "https://example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if configured.Credential != "" || channel.closed || platform.request.ParentHostID != "parent-host" {
		t.Fatalf("attached configuration is invalid: %+v closed=%v request=%+v", configured, channel.closed, platform.request)
	}
	response := relay.HandleNearbyNATS(context.Background(), protocol.NatsRequest{
		HostID: "child-host", Request: protocol.Request{Protocol: protocol.NatsProtocol, ID: "request-1"},
	})
	if response.Error != nil || response.ID != "request-1" {
		t.Fatalf("relay failed: %+v", response)
	}
	relay.Detach("child-host")
	if !channel.closed {
		t.Fatal("detaching an attached device did not close its channel")
	}
}
