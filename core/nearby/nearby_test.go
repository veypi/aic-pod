package nearby

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/veypi/aic-pod/core/protocol"
)

const testUID = "0123456789abcdef0123456789abcdef"
const testChildHost = testUID + "0002"

func nearbyCredential(hostID string) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"uid":%q,"ver":1,"type":"static"}`, hostID[:32])))
	return hostID + ".e30." + payload + ".sig.secret"
}

type fakeTransport struct{ channel *fakeChannel }

func (f fakeTransport) Scan(context.Context) (<-chan Device, error) {
	ch := make(chan Device, 1)
	ch <- Device{DiscoveryID: "ble-1", Transport: "ble", DeviceUUID: "watch-uuid"}
	close(ch)
	return ch, nil
}
func (f fakeTransport) Open(context.Context, Device) (Channel, error) { return f.channel, nil }

type fakeChannel struct {
	ops             []string
	closed          bool
	lastApply       map[string]any
	lastRelayOuter  map[string]any
	relayOuterProto string // 非空时覆盖外层 protocol，用于负例测试
	relayInnerProto string // 非空时覆盖内层工具 response.protocol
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
			ClientName: "Sensor", ClientType: "ble-sensor", ClientOS: "rtos", ClientVersion: "v1.2.3"}
	case "apply":
		f.lastApply = body
		value = map[string]any{"protocol": protocol.NearbyProtocol, "ok": true}
	case "relay":
		f.lastRelayOuter = body
		var envelope protocol.NatsRequest
		encoded, _ := json.Marshal(body["nats_request"])
		_ = json.Unmarshal(encoded, &envelope)
		inner := protocol.Reply(protocol.ToolProtocol, envelope.Request.ID, map[string]any{"target": envelope.HostID}, nil)
		if f.relayInnerProto != "" {
			inner.Protocol = f.relayInnerProto
		}
		outerProto := protocol.NearbyProtocol
		if f.relayOuterProto != "" {
			outerProto = f.relayOuterProto
		}
		value = map[string]any{"protocol": outerProto, "response": inner}
	default:
		return errors.New("unknown operation")
	}
	encoded, _ := json.Marshal(value)
	return json.Unmarshal(encoded, response)
}

type fakePlatform struct {
	ensures   []EnsureRequest
	issues    []IssueRequest
	hostID    string
	issueErr  error
	lastIssue *IssuedCredential
}

func (f *fakePlatform) EnsureDevice(_ context.Context, req EnsureRequest) (*DeviceConnection, error) {
	f.ensures = append(f.ensures, req)
	return &DeviceConnection{HostID: f.hostID, HostRef: "0002", UID: testUID}, nil
}

func (f *fakePlatform) IssueDeviceCredential(_ context.Context, req IssueRequest) (*IssuedCredential, error) {
	f.issues = append(f.issues, req)
	if f.issueErr != nil {
		return nil, f.issueErr
	}
	return &IssuedCredential{HostID: f.hostID, HostRef: "0002", UID: testUID, KeyID: "key-1", Version: 3,
		ExpiresAt: "2027-12-28T00:00:00Z", Credential: nearbyCredential(f.hostID)}, nil
}

func TestDirectConfigurationEnsuresThenIssuesWithExplicitAndDefaultTTL(t *testing.T) {
	for _, tc := range []struct{ inTTL, wantTTL int64 }{{3600, 3600}, {0, 315360000}} {
		channel := &fakeChannel{}
		platform := &fakePlatform{hostID: testChildHost}
		service := Service{Transport: fakeTransport{channel: channel}, Platform: platform}
		configured, err := service.Configure(context.Background(), Device{Transport: "ble", DeviceUUID: "watch-uuid", Name: "ESP"}, ConfigureRequest{
			Mode: protocol.NearbyOperationDirect, LifetimeSeconds: tc.inTTL, ServerOrigin: "https://example.com",
			Network: &NetworkConfig{SSID: "wifi", Password: "secret"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if configured.HostID != testChildHost || !channel.closed || !reflect.DeepEqual(channel.ops, []string{"hello", "apply"}) {
			t.Fatalf("direct configuration did not finish cleanly: %+v ops=%v", configured, channel.ops)
		}
		encoded, _ := json.Marshal(configured)
		if strings.Contains(string(encoded), "credential") {
			t.Fatalf("configured bridge response must not contain a credential: %s", encoded)
		}
		if len(platform.ensures) != 1 || len(platform.issues) != 1 || platform.issues[0].TTLSeconds != tc.wantTTL {
			t.Fatalf("ensure/issues = %+v / %+v", platform.ensures, platform.issues)
		}
		e := platform.ensures[0]
		if e.DeviceUUID != "watch-uuid" || e.Name != "Sensor" || e.Type != "ble-sensor" || e.OS != "rtos" || e.ParentHostID != "" {
			t.Fatalf("unexpected ensure request: %+v", e)
		}
		if platform.issues[0].HostID != testChildHost || channel.lastApply["credential"] != nearbyCredential(testChildHost) ||
			channel.lastApply["server_origin"] != "https://example.com" {
			t.Fatalf("apply/issue mismatch: %+v", channel.lastApply)
		}
	}
}

func TestDirectIssueFailureClosesChannelWithoutApply(t *testing.T) {
	channel := &fakeChannel{}
	platform := &fakePlatform{hostID: testChildHost, issueErr: errors.New("quota")}
	relay := &Relay{}
	service := Service{Transport: fakeTransport{channel: channel}, Platform: platform, Relay: relay}
	_, err := service.Configure(context.Background(), Device{Transport: "ble"}, ConfigureRequest{Mode: protocol.NearbyOperationDirect})
	if err == nil || !strings.Contains(err.Error(), "quota") || !channel.closed || channel.lastApply != nil || len(relay.AttachedPresence()) != 0 {
		t.Fatalf("issue failure leaked state: err=%v ops=%v", err, channel.ops)
	}
}

func TestHTTPPlatformEnsureAndIssueWithSitePath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != "http://"+r.Host || r.Header.Get("Authorization") != "Bearer token" {
			t.Errorf("unexpected headers: origin=%q auth=%q", r.Header.Get("Origin"), r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/prefix/api/link/ensure":
			if len(body) != 5 || body["name"] != "Band" || body["type"] != "band" || body["os"] != "rtos" || body["parent_host_id"] != "p1" {
				t.Errorf("ensure body = %+v", body)
			}
			_, _ = w.Write([]byte(`{"host_id":"h1","host_ref":"0001","uid":"u1"}`))
		case "/prefix/api/link/issue":
			if len(body) != 2 || body["host_id"] != "h1" || body["ttl_seconds"] != float64(3600) {
				t.Errorf("issue body = %+v", body)
			}
			_, _ = w.Write([]byte(`{"host_id":"h1","host_ref":"0001","uid":"u1","key_id":"k1","version":1,"expires_at":"2027-01-01T00:00:00Z","credential":"h1.cred"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	platform := HTTPPlatform{Origin: server.URL + "/prefix", AccessToken: func(context.Context) (string, error) { return "token", nil }}
	connection, err := platform.EnsureDevice(context.Background(), EnsureRequest{DeviceUUID: "d1", Name: "Band", Type: "band", OS: "rtos", ParentHostID: "p1"})
	if err != nil || connection.HostID != "h1" {
		t.Fatalf("HTTP ensure: %+v %v", connection, err)
	}
	issued, err := platform.IssueDeviceCredential(context.Background(), IssueRequest{HostID: "h1", TTLSeconds: 3600})
	if err != nil || issued.Credential != "h1.cred" || issued.KeyID != "k1" || issued.Version != 1 {
		t.Fatalf("HTTP issue: %+v %v", issued, err)
	}
}

func TestAttachedConfigurationIsClosedBeforeOpeningOrEnsuring(t *testing.T) {
	channel := &fakeChannel{}
	relay := &Relay{}
	platform := &fakePlatform{hostID: testChildHost}
	service := Service{Transport: fakeTransport{channel: channel}, Platform: platform, Relay: relay}
	_, err := service.Configure(context.Background(), Device{Transport: "ble"}, ConfigureRequest{
		Mode: protocol.NearbyOperationAttached, ParentHostID: "parent-host", ServerOrigin: "https://example.com",
	})
	if err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("attached must report its real availability boundary: %v", err)
	}
	if len(channel.ops) != 0 || len(platform.ensures) != 0 || len(platform.issues) != 0 || len(relay.AttachedPresence()) != 0 {
		t.Fatalf("closed attached flow produced side effects: ops=%v ensures=%v presence=%v", channel.ops, platform.ensures, relay.AttachedPresence())
	}
}

func TestRelaySeparatesOuterNearbyProtocolFromInnerToolResponse(t *testing.T) {
	childHost := testUID + "0009"
	newRequest := func() protocol.NatsRequest {
		return protocol.NatsRequest{HostID: childHost, Request: protocol.Request{
			Protocol: protocol.ToolProtocol, ID: "req_relay_1", Action: protocol.ActionFS,
		}}
	}
	attached := func(ch *fakeChannel) *Relay {
		r := &Relay{}
		if err := r.Attach(childHost, ch); err != nil {
			t.Fatal(err)
		}
		return r
	}

	okCh := &fakeChannel{}
	okRelay := attached(okCh)
	got := okRelay.HandleNearbyNATS(context.Background(), newRequest())
	if got.Error != nil || got.Protocol != protocol.ToolProtocol || got.ID != "req_relay_1" {
		t.Fatalf("relay did not return inner tool response: %+v", got)
	}
	if okCh.lastRelayOuter["protocol"] != protocol.NearbyProtocol || okCh.lastRelayOuter["op"] != "relay" || okCh.lastRelayOuter["nats_request"] == nil {
		t.Fatalf("relay outer request frame wrong: %+v", okCh.lastRelayOuter)
	}

	badOuter := &fakeChannel{relayOuterProto: protocol.ToolProtocol}
	if resp := attached(badOuter).HandleNearbyNATS(context.Background(), newRequest()); resp.Error == nil {
		t.Fatal("relay accepted inner tool response without matching outer Nearby protocol")
	}
	badInner := &fakeChannel{relayInnerProto: protocol.NearbyProtocol}
	if resp := attached(badInner).HandleNearbyNATS(context.Background(), newRequest()); resp.Error == nil {
		t.Fatal("relay accepted inner tool response with Nearby protocol in inner protocol field")
	}
}

func TestRelayCloseClosesEveryAttachedChannel(t *testing.T) {
	first := &fakeChannel{}
	second := &fakeChannel{}
	relay := &Relay{}
	if err := relay.Attach("child-1", first); err != nil {
		t.Fatal(err)
	}
	if err := relay.Attach("child-2", second); err != nil {
		t.Fatal(err)
	}
	relay.Close()
	if !first.closed || !second.closed || len(relay.AttachedPresence()) != 0 {
		t.Fatalf("relay close left channels: first=%v second=%v presence=%+v", first.closed, second.closed, relay.AttachedPresence())
	}
	relay.Close() // 幂等；空 Relay 也可用于退出清理。
}
