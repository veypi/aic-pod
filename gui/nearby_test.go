package gui

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/veypi/aic-pod/core/nearby"
)

type fakeDesktopNearbyTransport struct {
	devices []nearby.Device
}

func (f *fakeDesktopNearbyTransport) Scan(context.Context) (<-chan nearby.Device, error) {
	out := make(chan nearby.Device, len(f.devices))
	for _, device := range f.devices {
		out <- device
	}
	close(out)
	return out, nil
}

func (f *fakeDesktopNearbyTransport) Open(context.Context, nearby.Device) (nearby.Channel, error) {
	return nil, errors.New("not implemented")
}

func TestDesktopNearbyScanAndDetachBridge(t *testing.T) {
	controller := &nearbyController{
		transport: &fakeDesktopNearbyTransport{devices: []nearby.Device{{DiscoveryID: "p1", Transport: "ble", Name: "Ring"}}},
		relay:     &nearby.Relay{},
	}
	result, err := controller.scan(json.RawMessage(`{"timeout":1}`))
	if err != nil {
		t.Fatal(err)
	}
	devices := result.(map[string]any)["devices"].([]nearby.Device)
	if len(devices) != 1 || devices[0].DiscoveryID != "p1" {
		t.Fatalf("scan result = %+v", result)
	}
	if _, err = controller.detach(json.RawMessage(`{}`)); err == nil {
		t.Fatal("detach without host_id must fail")
	}
	detached, err := controller.detach(json.RawMessage(`{"host_id":"child-1"}`))
	if err != nil || detached.(map[string]any)["ok"] != true {
		t.Fatalf("detach = %+v, %v", detached, err)
	}
}

func TestHostCallDispatchesNearby(t *testing.T) {
	host := &Host{nearby: &nearbyController{
		transport: &fakeDesktopNearbyTransport{},
		relay:     &nearby.Relay{},
	}}
	result, err := host.Call("nearby_scan", json.RawMessage(`{"timeout":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.(map[string]any)["devices"].([]nearby.Device)) != 0 {
		t.Fatalf("scan result = %+v", result)
	}
}
