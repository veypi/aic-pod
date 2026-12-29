//go:build aic_desktop && (darwin || windows || linux)

package nearby

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tinygo.org/x/bluetooth"
)

type fakeBLEAdapter struct {
	scanErr    error
	resetCalls int
	zeroDevice bool
	mu         sync.Mutex
	stopped    chan struct{}
	once       sync.Once
}

func (f *fakeBLEAdapter) Enable() error { return nil }

func (f *fakeBLEAdapter) Reset() error {
	f.resetCalls++
	return nil
}

type fakeAdvertisement struct{}

func (fakeAdvertisement) LocalName() string { return "AIC ESP32" }
func (fakeAdvertisement) HasServiceUUID(uuid bluetooth.UUID) bool {
	return uuid == nearbyServiceUUID
}
func (fakeAdvertisement) ServiceUUIDs() []bluetooth.UUID                        { return []bluetooth.UUID{nearbyServiceUUID} }
func (fakeAdvertisement) Bytes() []byte                                         { return nil }
func (fakeAdvertisement) ManufacturerData() []bluetooth.ManufacturerDataElement { return nil }
func (fakeAdvertisement) ServiceData() []bluetooth.ServiceDataElement           { return nil }

type slowStopAdapter struct {
	fakeBLEAdapter
	started    chan struct{}
	stopCalled chan struct{}
	returned   chan struct{}
	stopOnce   sync.Once
}

func (a *slowStopAdapter) Scan(callback func(*bluetooth.Adapter, bluetooth.ScanResult)) error {
	close(a.started)
	<-a.stopCalled
	// 模拟 WinRT watcher.Stop() 后异步 Stopped 事件的延迟。
	time.Sleep(60 * time.Millisecond)
	close(a.returned)
	return nil
}

func (a *slowStopAdapter) StopScan() error {
	a.stopOnce.Do(func() { close(a.stopCalled) })
	return nil
}

func TestBLEScanClosesOutputOnlyAfterNativeScanExits(t *testing.T) {
	adapter := &slowStopAdapter{
		started:    make(chan struct{}),
		stopCalled: make(chan struct{}),
		returned:   make(chan struct{}),
	}
	transport := &BLETransport{adapter: adapter, enabled: true}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	devices, err := transport.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-adapter.started:
	case <-time.After(time.Second):
		t.Fatal("native scan did not start")
	}
	for range devices {
	}
	select {
	case <-adapter.returned:
	default:
		t.Fatal("Scan output closed before native adapter.Scan returned; next Open would race errScanning")
	}
	if err := transport.ScanError(); err != nil {
		t.Fatalf("ScanError = %v, want nil on clean timeout", err)
	}
}

func (f *fakeBLEAdapter) Scan(callback func(*bluetooth.Adapter, bluetooth.ScanResult)) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	address := bluetooth.Address{}
	address.Set(testBLEDiscoveryID())
	callback(nil, bluetooth.ScanResult{Address: address, AdvertisementPayload: fakeAdvertisement{}})
	f.mu.Lock()
	if f.stopped == nil {
		f.stopped = make(chan struct{})
	}
	stopped := f.stopped
	f.mu.Unlock()
	<-stopped // 与 TinyGo 三端实现一致：Scan 阻塞到 StopScan。
	return nil
}

func (f *fakeBLEAdapter) StopScan() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped == nil {
		f.stopped = make(chan struct{})
	}
	f.once.Do(func() { close(f.stopped) })
	return nil
}

func (f *fakeBLEAdapter) Connect(bluetooth.Address, bluetooth.ConnectionParams) (bluetooth.Device, error) {
	if f.zeroDevice {
		return bluetooth.Device{}, nil
	}
	return bluetooth.Device{}, errors.New("not implemented")
}

func TestBLEScanReturnsWhileNativeScanBlocks(t *testing.T) {
	adapter := &fakeBLEAdapter{}
	transport := &BLETransport{adapter: adapter}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	result := make(chan struct {
		devices <-chan Device
		err     error
	}, 1)
	go func() {
		devices, err := transport.Scan(ctx)
		result <- struct {
			devices <-chan Device
			err     error
		}{devices: devices, err: err}
	}()
	var devices <-chan Device
	select {
	case scanned := <-result:
		if scanned.err != nil {
			t.Fatal(scanned.err)
		}
		devices = scanned.devices
	case <-time.After(time.Second):
		t.Fatal("Transport.Scan blocked behind the native scanning call")
	}
	for range devices {
	}
	if err := transport.ScanError(); err != nil {
		t.Fatal(err)
	}
}

// testBLEDiscoveryID 返回当前平台 tinygo Address.Set 能解析的格式：
// macOS 为外设 UUID，Windows/Linux 为冒号分隔 MAC（ParseMAC 仅接受数字/大写十六进制）。
func testBLEDiscoveryID() string {
	if runtime.GOOS == "darwin" {
		return "05f98272-0ab8-6087-30d2-a14ff69cf051"
	}
	return "02:11:33:44:55:66"
}

func TestBLEOpenResetsOnlyWithoutLiveChannels(t *testing.T) {
	adapter := &fakeBLEAdapter{}
	transport := &BLETransport{adapter: adapter, enabled: true}
	if _, err := transport.Open(context.Background(), Device{DiscoveryID: testBLEDiscoveryID(), Transport: "ble"}); err == nil {
		t.Fatal("fake connect must fail")
	}
	if adapter.resetCalls != 1 {
		t.Fatalf("reset calls = %d, want 1", adapter.resetCalls)
	}
	transport.active = 1
	transport.enabled = true
	if _, err := transport.Open(context.Background(), Device{DiscoveryID: testBLEDiscoveryID(), Transport: "ble"}); err == nil {
		t.Fatal("fake connect must fail")
	}
	if adapter.resetCalls != 1 {
		t.Fatalf("reset with live channel = %d, want still 1", adapter.resetCalls)
	}
}

func TestBLEOpenZeroDeviceExplainsStalePairingRecovery(t *testing.T) {
	adapter := &fakeBLEAdapter{zeroDevice: true}
	transport := &BLETransport{adapter: adapter, enabled: true}
	_, err := transport.Open(context.Background(), Device{DiscoveryID: testBLEDiscoveryID(), Transport: "ble"})
	if err == nil || !strings.Contains(err.Error(), "reset or re-flashed") || !strings.Contains(err.Error(), "forget it in system Bluetooth settings") {
		t.Fatalf("zero-device error is not actionable: %v", err)
	}
}

func TestBLEOpenCannotTakeOverAnActiveScan(t *testing.T) {
	adapter := &fakeBLEAdapter{}
	transport := &BLETransport{adapter: adapter}
	ctx, cancel := context.WithCancel(context.Background())
	devices, err := transport.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = transport.Open(context.Background(), Device{DiscoveryID: testBLEDiscoveryID(), Transport: "ble"}); err == nil || !strings.Contains(err.Error(), "scan or open") {
		t.Fatalf("Open must not take over the adapter during Scan: %v", err)
	}
	cancel()
	for range devices {
	}
}

func TestBLEScanSurfacesAsynchronousNativeError(t *testing.T) {
	adapter := &fakeBLEAdapter{scanErr: errors.New("Bluetooth permission was not granted")}
	transport := &BLETransport{adapter: adapter}
	devices, err := transport.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for range devices {
	}
	if err := transport.ScanError(); err == nil || err.Error() != adapter.scanErr.Error() {
		t.Fatalf("ScanError = %v, want %v", err, adapter.scanErr)
	}
}
