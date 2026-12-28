//go:build aic_desktop && (darwin || windows || linux)

package nearby

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"tinygo.org/x/bluetooth"
)

var (
	nearbyServiceUUID  = mustBluetoothUUID("A1C00001-0000-4000-8000-000000000001")
	nearbyCommandUUID  = mustBluetoothUUID("A1C00002-0000-4000-8000-000000000002")
	nearbyResponseUUID = mustBluetoothUUID("A1C00003-0000-4000-8000-000000000003")
)

func mustBluetoothUUID(raw string) bluetooth.UUID {
	uuid, err := bluetooth.ParseUUID(raw)
	if err != nil {
		panic(err)
	}
	return uuid
}

func BLESupported() bool { return true }

type bleAdapter interface {
	Enable() error
	Scan(func(*bluetooth.Adapter, bluetooth.ScanResult)) error
	StopScan() error
	Connect(bluetooth.Address, bluetooth.ConnectionParams) (bluetooth.Device, error)
	Reset() error
}

type BLETransport struct {
	adapter bleAdapter
	pairer  blePairer

	enableMu sync.Mutex
	enabled  bool
	openMu   sync.Mutex
	activeMu sync.Mutex
	active   int
	scanMu   sync.Mutex
	errMu    sync.RWMutex
	scanErr  error
}

func NewBLETransport() Transport {
	return &BLETransport{adapter: bluetooth.DefaultAdapter, pairer: newBLEPairer()}
}

func (t *BLETransport) prepareOpen() error {
	return t.enable()
}

func (t *BLETransport) hasLiveChannels() bool {
	t.activeMu.Lock()
	defer t.activeMu.Unlock()
	return t.active > 0
}

func (t *BLETransport) channelOpened() {
	t.activeMu.Lock()
	t.active++
	t.activeMu.Unlock()
}

func (t *BLETransport) channelClosed() {
	t.activeMu.Lock()
	if t.active > 0 {
		t.active--
	}
	t.activeMu.Unlock()
}

func (t *BLETransport) enable() error {
	t.enableMu.Lock()
	defer t.enableMu.Unlock()
	if t.enabled {
		return nil
	}
	if err := t.adapter.Enable(); err != nil {
		return err
	}
	t.enabled = true
	return nil
}

func (t *BLETransport) resetAdapter() error {
	t.enableMu.Lock()
	defer t.enableMu.Unlock()
	if err := t.adapter.Reset(); err != nil {
		return err
	}
	t.enabled = false
	return nil
}

func (t *BLETransport) setScanError(err error) {
	if err == nil {
		return
	}
	t.errMu.Lock()
	t.scanErr = err
	t.errMu.Unlock()
}

// ScanError 补充 Transport.Scan 的启动后错误面：Windows/Linux 的 TinyGo Scan
// 会一直阻塞到 StopScan，GUI 在结果 channel 关闭后读取这里并展示真实错误。
func (t *BLETransport) ScanError() error {
	t.errMu.RLock()
	defer t.errMu.RUnlock()
	return t.scanErr
}

type bleScanState struct {
	out  chan Device
	done chan struct{}
}

func (s *bleScanState) emit(device Device) {
	// done 只在原生 Scan 返回后关闭，out 又在 done 之后关闭；原生 Scan 退出后
	// 不会再触发回调，因此无需额外互斥锁也不会向已关闭的 out 发送。
	select {
	case s.out <- device:
	case <-s.done:
	}
}

func (t *BLETransport) scanCallback(state *bleScanState, seen map[string]string, seenMu *sync.Mutex) func(*bluetooth.Adapter, bluetooth.ScanResult) {
	return func(_ *bluetooth.Adapter, result bluetooth.ScanResult) {
		if result.AdvertisementPayload == nil || !result.HasServiceUUID(nearbyServiceUUID) {
			return
		}
		id := result.Address.String()
		name := result.LocalName()
		seenMu.Lock()
		previousName, duplicate := seen[id]
		seen[id] = name
		seenMu.Unlock()
		if duplicate && (previousName != "" || name == "") {
			return
		}
		if name == "" {
			name = "AIC Device"
		}
		// Windows 的 Scan Response 是独立事件：同一 ID 后到真实名称时再发一次，
		// GUI 按 ID 合并并替换占位名，而不是留下重复设备。
		state.emit(Device{DiscoveryID: id, Transport: "ble", Name: name})
	}
}

func (t *BLETransport) Scan(ctx context.Context) (<-chan Device, error) {
	// Scan/Open 共用同一个 transport 操作所有权，避免两个调用方分别控制
	// 全局 adapter 的 Scan/StopScan/Reset。所有权直到异步扫描结束才释放。
	if !t.openMu.TryLock() {
		return nil, errors.New("another nearby BLE open is already active")
	}
	if !t.scanMu.TryLock() {
		t.openMu.Unlock()
		return nil, errors.New("another nearby BLE scan is already active")
	}
	if err := t.enable(); err != nil {
		t.scanMu.Unlock()
		t.openMu.Unlock()
		return nil, err
	}
	t.errMu.Lock()
	t.scanErr = nil
	t.errMu.Unlock()
	out := make(chan Device)
	state := &bleScanState{out: out, done: make(chan struct{})}
	seen := map[string]string{}
	seenMu := &sync.Mutex{}
	callback := t.scanCallback(state, seen, seenMu)

	// TinyGo 的 Scan 在三个桌面平台都会阻塞到 StopScan；Windows 的 StopScan 本身
	// 只是异步发起 WinRT watcher.Stop()，必须等原生 Scan 真正返回（内部 watcher
	// 清空）后才能关闭 out 并释放 openMu/scanMu，否则紧随其后的 Open 会撞
	// "bluetooth: a scan is already in progress"。
	nativeResult := make(chan error, 1)
	go func() {
		nativeResult <- t.adapter.Scan(callback)
	}()
	go func() {
		var finalErr error
		select {
		case nativeErr := <-nativeResult:
			finalErr = nativeErr
		case <-ctx.Done():
			stopErr := t.adapter.StopScan()
			nativeErr := <-nativeResult
			// 正常超时时 StopScan 成功且原生 Scan 正常返回，ScanError 保持 nil；
			// 启动失败等异常经 ScanError 返回给 GUI，不能伪装成“没有发现设备”。
			if nativeErr != nil {
				finalErr = nativeErr
			} else {
				finalErr = stopErr
			}
		}
		t.setScanError(finalErr)
		close(state.done)
		close(state.out)
		t.scanMu.Unlock()
		t.openMu.Unlock()
	}()
	return out, nil
}

type bleConnectResult struct {
	device bluetooth.Device
	err    error
}

func (t *BLETransport) discoverForOpen(ctx context.Context, address bluetooth.Address) error {
	if !t.scanMu.TryLock() {
		return errors.New("another nearby BLE scan is already active")
	}
	defer t.scanMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	found := make(chan struct{})
	scanErr := make(chan error, 1)
	var foundOnce sync.Once
	go func() {
		scanErr <- t.adapter.Scan(func(_ *bluetooth.Adapter, result bluetooth.ScanResult) {
			if result.Address.String() != address.String() || result.AdvertisementPayload == nil || !result.HasServiceUUID(nearbyServiceUUID) {
				return
			}
			foundOnce.Do(func() {
				close(found)
				_ = t.adapter.StopScan()
			})
		})
	}()
	select {
	case <-found:
		if err := <-scanErr; err != nil {
			return err
		}
		return nil
	case err := <-scanErr:
		return err
	case <-ctx.Done():
		_ = t.adapter.StopScan()
		<-scanErr
		return ctx.Err()
	}
}

func (t *BLETransport) connect(ctx context.Context, address bluetooth.Address) (bluetooth.Device, error) {
	resultCh := make(chan bleConnectResult, 1)
	go func() {
		connected, err := t.adapter.Connect(address, bluetooth.ConnectionParams{
			ConnectionTimeout: bluetooth.NewDuration(15 * time.Second),
		})
		if ctx.Err() != nil && err == nil {
			_ = connected.Disconnect()
		}
		resultCh <- bleConnectResult{device: connected, err: err}
	}()
	select {
	case result := <-resultCh:
		if result.err != nil {
			return bluetooth.Device{}, result.err
		}
		if result.device.Address == (bluetooth.Address{}) {
			// TinyGo Darwin 在立即断开时可能返回零值 Device + nil error，且会丢掉
			// CoreBluetooth 的原始错误。给出可执行的恢复提示，但不把所有断连都断言成配对失效。
			return bluetooth.Device{}, errors.New("nearby BLE disconnected before GATT discovery; if the device was reset or re-flashed, forget it in system Bluetooth settings and retry")
		}
		return result.device, nil
	case <-ctx.Done():
		return bluetooth.Device{}, ctx.Err()
	}
}

func (t *BLETransport) Open(ctx context.Context, device Device) (Channel, error) {
	if !t.openMu.TryLock() {
		return nil, errors.New("another nearby BLE scan or open is already active")
	}
	defer t.openMu.Unlock()
	if device.Transport != "" && device.Transport != "ble" {
		return nil, fmt.Errorf("unsupported nearby transport: %s", device.Transport)
	}
	if strings.TrimSpace(device.DiscoveryID) == "" {
		return nil, errors.New("nearby BLE discovery_id is required")
	}
	if err := t.prepareOpen(); err != nil {
		return nil, err
	}
	address := bluetooth.Address{}
	address.Set(device.DiscoveryID)
	if raw := address.String(); raw == "" || raw == "00:00:00:00:00:00" || raw == "00000000-0000-0000-0000-000000000000" {
		return nil, errors.New("invalid nearby BLE discovery_id")
	}
	var connected bluetooth.Device
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = t.discoverForOpen(ctx, address); err != nil {
			return nil, err
		}
		connected, err = t.connect(ctx, address)
		if err == nil {
			break
		}
		if attempt == 1 || t.hasLiveChannels() {
			return nil, err
		}
		// 仅在首次失败且没有 attached 通道时重建 manager，清除 stale handle。
		if resetErr := t.resetAdapter(); resetErr != nil {
			return nil, resetErr
		}
		if enableErr := t.enable(); enableErr != nil {
			return nil, enableErr
		}
	}
	fail := func(err error) (Channel, error) {
		_ = connected.Disconnect()
		return nil, err
	}
	if t.pairer != nil {
		// Windows WinRT 不会在外设 Security Request 后可靠完成配对，也不会在写入时
		// 像 CoreBluetooth 那样挂起等待配对；必须在 GATT 订阅/写入前显式确保已配对。
		if err = t.pairer.EnsurePaired(ctx, address); err != nil {
			return fail(fmt.Errorf("nearby BLE pairing: %w", err))
		}
	}
	services, err := connected.DiscoverServices([]bluetooth.UUID{nearbyServiceUUID})
	if err != nil {
		return fail(err)
	}
	if len(services) != 1 {
		return fail(errors.New("nearby GATT service was not found"))
	}
	characteristics, err := services[0].DiscoverCharacteristics([]bluetooth.UUID{nearbyCommandUUID, nearbyResponseUUID})
	if err != nil {
		return fail(err)
	}
	if len(characteristics) != 2 {
		return fail(errors.New("nearby GATT characteristics are incomplete"))
	}
	channel := &BLEChannel{
		device:        connected,
		pairer:        t.pairer,
		command:       characteristics[0],
		notifications: make(chan []byte, 64),
		done:          make(chan struct{}),
	}
	if err = characteristics[1].EnableNotifications(channel.notify); err != nil {
		return fail(err)
	}
	mtu, err := characteristics[0].GetMTU()
	if err != nil {
		return fail(err)
	}
	if mtu <= bleFrameHeaderSize {
		return fail(errors.New("nearby BLE MTU is too small"))
	}
	channel.mtu = int(mtu)
	channel.owner = t
	t.channelOpened()
	return channel, nil
}

type BLEChannel struct {
	mu            sync.Mutex
	owner         *BLETransport
	device        bluetooth.Device
	pairer        blePairer
	command       bluetooth.DeviceCharacteristic
	mtu           int
	notifications chan []byte
	done          chan struct{}
	closeOnce     sync.Once
	nextMessageID uint16
	assembler     bleFrameAssembler
}

func (c *BLEChannel) notify(buf []byte) {
	data := append([]byte(nil), buf...)
	select {
	case c.notifications <- data:
	case <-c.done:
	}
}

func (c *BLEChannel) Exchange(ctx context.Context, request, response any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return errors.New("nearby BLE channel is closed")
	default:
	}
	if connected, err := c.device.Connected(); err != nil || !connected {
		if err != nil {
			return err
		}
		return errors.New("nearby BLE channel is not connected")
	}
	message, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if len(message) > maxBLEMessageSize {
		return fmt.Errorf("nearby BLE request exceeds %d bytes", maxBLEMessageSize)
	}
	if c.nextMessageID == 0 {
		c.nextMessageID = 1
	}
	messageID := c.nextMessageID
	c.nextMessageID++
	if c.nextMessageID == 0 {
		c.nextMessageID = 1
	}
	frames, err := fragmentBLEMessage(messageID, message, c.mtu)
	if err != nil {
		return err
	}
	writeFrames := func() error {
		for _, frame := range frames {
			if _, werr := c.command.Write(frame); werr != nil {
				return werr
			}
		}
		return nil
	}
	c.assembler.reset()
	if err = writeFrames(); err != nil {
		if c.pairer == nil || !isBLEAuthSecurityError(err) {
			return err
		}
		// Windows 显示已配对但 ESP32 端 bond 已丢（或反向）时，ATT 层在调用 ESP32
		// 回调前就拒绝了写入；解绑重配一次后从头重发整组消息，只重试一次。
		if rerr := c.pairer.RecoverAuth(ctx, c.device.Address); rerr != nil {
			return fmt.Errorf("nearby BLE write failed (%v) and pairing recovery failed: %w", err, rerr)
		}
		c.assembler.reset()
		if err = writeFrames(); err != nil {
			return fmt.Errorf("nearby BLE write still rejected after re-pairing (forget AIC ESP32 in system Bluetooth settings and retry): %w", err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return errors.New("nearby BLE channel is closed")
		case data := <-c.notifications:
			frame, decodeErr := decodeBLEFrame(data)
			if decodeErr != nil {
				return decodeErr
			}
			if frame.messageID != messageID {
				continue // 上一次超时后的迟到响应，不属于当前交换。
			}
			complete, pushErr := c.assembler.push(frame)
			if pushErr != nil {
				return pushErr
			}
			if complete == nil {
				continue
			}
			if response == nil {
				if !json.Valid(complete) {
					return errors.New("nearby BLE response is invalid JSON")
				}
				return nil
			}
			if err = json.Unmarshal(complete, response); err != nil {
				return fmt.Errorf("invalid nearby BLE exchange result: %w", err)
			}
			return nil
		}
	}
}

func (c *BLEChannel) Close() error {
	// done 先关闭，Exchange 即使在等待响应也会立即退出；Close 不等待 c.mu，
	// 避免 Relay 持锁关闭旧通道时与在途 Exchange 相互等待。
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.device.Disconnect()
		if c.owner != nil {
			c.owner.channelClosed()
		}
	})
	return nil
}
