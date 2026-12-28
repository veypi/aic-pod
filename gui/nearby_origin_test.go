package gui

import (
	"errors"
	"net"
	"testing"
)

func fixedNearbyLAN() (net.IP, error) { return net.ParseIP("192.168.31.3"), nil }

func TestNearbyServerOriginMapsLoopbackToLAN(t *testing.T) {
	origin, err := nearbyServerOriginWithLAN("http://localhost:4002/base/", fixedNearbyLAN)
	if err != nil {
		t.Fatal(err)
	}
	if origin != "http://192.168.31.3:4002/base" {
		t.Fatalf("origin = %q", origin)
	}
	origin, err = nearbyServerOriginWithLAN("http://127.0.0.1:4002", fixedNearbyLAN)
	if err != nil || origin != "http://192.168.31.3:4002" {
		t.Fatalf("IPv4 loopback origin = %q, %v", origin, err)
	}
}

func TestNearbyServerOriginLeavesRemoteOriginUntouched(t *testing.T) {
	called := false
	origin, err := nearbyServerOriginWithLAN("https://ivec.ai/base", func() (net.IP, error) {
		called = true
		return nil, errors.New("must not be called")
	})
	if err != nil || called || origin != "https://ivec.ai/base" {
		t.Fatalf("origin = %q, called=%v, err=%v", origin, called, err)
	}
}

func TestValidateNearbyServerOrigin(t *testing.T) {
	origin, err := validateNearbyServerOrigin(" https://aic.lan:4002/base/ ")
	if err != nil || origin != "https://aic.lan:4002/base" {
		t.Fatalf("origin = %q, %v", origin, err)
	}
	for _, invalid := range []string{"ftp://aic.lan", "https://user:pass@aic.lan", "https://aic.lan/?x=1", "https://aic.lan/#x"} {
		if _, err := validateNearbyServerOrigin(invalid); err == nil {
			t.Fatalf("%q must be rejected", invalid)
		}
	}
}

func TestNearbyServerOriginRequiresReachableLANForLoopback(t *testing.T) {
	_, err := nearbyServerOriginWithLAN("http://localhost:4002", func() (net.IP, error) {
		return nil, errors.New("no LAN")
	})
	if err == nil || err.Error() != "no LAN" {
		t.Fatalf("error = %v", err)
	}
}
