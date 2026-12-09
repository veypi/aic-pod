package host

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestBroadWalkRootsCoversHomeAndAncestors(t *testing.T) {
	t.Setenv("HOME", "/Users/someone")
	if got, want := broadWalkRoots(), []string{"/Users/someone", "/Users", "/"}; !slices.Equal(got, want) {
		t.Fatalf("broadWalkRoots() = %v, want %v", got, want)
	}
}

func TestWalkGateCapsConcurrency(t *testing.T) {
	gate := newWalkGate(1)
	release, err := gate.acquire(context.Background())
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := gate.acquire(ctx); err == nil {
		t.Fatal("second acquire should not succeed while the only slot is held")
	}
	release()
	if _, err := gate.acquire(context.Background()); err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
}
