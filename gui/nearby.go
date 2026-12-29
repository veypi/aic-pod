package gui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/veypi/aic-pod/core/nearby"
	execHost "github.com/veypi/aic-pod/exec/host"
)

// nearbyController 是桌面原生近场能力的唯一所有者。Transport 不接触登录 token；
// Relay 与执行层共用，附属通道的 NATS 转发和 presence 不会因页面调用结束而丢失。
type nearbyController struct {
	transport nearby.Transport
	relay     *nearby.Relay

	mu      sync.Mutex
	origin  string
	service *nearby.Service
}

func newNearbyController() *nearbyController {
	controller := &nearbyController{transport: nearby.NewBLETransport(), relay: &nearby.Relay{}}
	execHost.SetNearbyRelay(controller.relay)
	return controller
}

func nearbyAccessToken(ctx context.Context) (string, error) {
	if appAuth == nil {
		return "", &authError{Message: "认证未就绪", Status: http.StatusUnauthorized}
	}
	access, _, ok := appAuth.state()
	if !ok || access.Value == "" {
		return "", &authError{Message: "未登录", Status: http.StatusUnauthorized}
	}
	claims, err := decodeJWT(access.Value)
	if err != nil {
		return "", err
	}
	if raw, ok := claims["exp"].(float64); ok && time.Until(time.Unix(int64(raw), 0)) < time.Minute {
		if err = appAuth.refresh(ctx); err != nil {
			return "", err
		}
		access, _, ok = appAuth.state()
		if !ok || access.Value == "" {
			return "", &authError{Message: "登录已失效", Status: http.StatusUnauthorized}
		}
	}
	return access.Value, nil
}

func (n *nearbyController) current() (*nearby.Service, error) {
	origin, err := platform()
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.service != nil && n.origin == origin {
		return n.service, nil
	}
	// 换服后旧 origin 的附属 Host 不属于新会话，不能跨账号继续转发。
	n.relay.Close()
	n.origin = origin
	n.service = &nearby.Service{
		Transport: n.transport,
		Relay:     n.relay,
		Platform: &nearby.HTTPPlatform{
			Origin:      origin,
			AccessToken: nearbyAccessToken,
		},
	}
	return n.service, nil
}

func (n *nearbyController) close() {
	n.mu.Lock()
	n.service = nil
	n.origin = ""
	n.mu.Unlock()
	n.relay.Close()
}

func (n *nearbyController) scan(params json.RawMessage) (any, error) {
	var input struct {
		Timeout float64 `json:"timeout"`
	}
	if err := decode(params, &input); err != nil {
		return nil, err
	}
	if input.Timeout == 0 {
		input.Timeout = 5
	}
	if input.Timeout < 1 {
		input.Timeout = 1
	}
	if input.Timeout > 30 {
		input.Timeout = 30
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(input.Timeout*float64(time.Second)))
	defer cancel()
	stream, err := n.transport.Scan(ctx)
	if err != nil {
		return nil, err
	}
	devices := make([]nearby.Device, 0)
	indices := map[string]int{}
	for device := range stream {
		if index, ok := indices[device.DiscoveryID]; ok {
			// 广播与 Scan Response 可能分别到达，保留同一设备并采用后到的真实名称。
			if device.Name != "" && device.Name != "AIC Device" {
				devices[index].Name = device.Name
			}
			continue
		}
		indices[device.DiscoveryID] = len(devices)
		devices = append(devices, device)
	}
	if provider, ok := n.transport.(interface{ ScanError() error }); ok {
		if scanErr := provider.ScanError(); scanErr != nil {
			return nil, scanErr
		}
	}
	if err = ctx.Err(); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	return map[string]any{"devices": devices}, nil
}

func (n *nearbyController) configure(params json.RawMessage) (any, error) {
	var input struct {
		DiscoveryID     string                `json:"discovery_id"`
		Transport       string                `json:"transport"`
		DeviceUUID      string                `json:"device_uuid"`
		Name            string                `json:"name"`
		Mode            string                `json:"mode"`
		ParentHostID    string                `json:"parent_host_id"`
		LifetimeSeconds int64                 `json:"lifetime_seconds"`
		ServerOrigin    string                `json:"server_origin"`
		Network         *nearby.NetworkConfig `json:"network"`
	}
	if err := decode(params, &input); err != nil {
		return nil, err
	}
	if input.Mode == "" {
		input.Mode = "direct"
	}
	if input.Transport == "" {
		input.Transport = "ble"
	}
	service, err := n.current()
	if err != nil {
		return nil, err
	}
	origin := strings.TrimSpace(input.ServerOrigin)
	if origin != "" {
		origin, err = validateNearbyServerOrigin(origin)
	} else {
		origin, err = platform()
		if err == nil {
			origin, err = nearbyServerOrigin(origin)
		}
	}
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	configured, err := service.Configure(ctx, nearby.Device{
		DiscoveryID: input.DiscoveryID,
		Transport:   input.Transport,
		DeviceUUID:  input.DeviceUUID,
		Name:        input.Name,
	}, nearby.ConfigureRequest{
		Mode:            input.Mode,
		ParentHostID:    input.ParentHostID,
		LifetimeSeconds: input.LifetimeSeconds,
		ServerOrigin:    origin,
		Network:         input.Network,
	})
	if err != nil {
		return nil, err
	}
	return configured, nil
}

func (n *nearbyController) detach(params json.RawMessage) (any, error) {
	var input struct {
		HostID string `json:"host_id"`
	}
	if err := decode(params, &input); err != nil {
		return nil, err
	}
	if input.HostID == "" {
		return nil, fmt.Errorf("nearby_detach: 缺少 host_id")
	}
	n.relay.Detach(input.HostID)
	return map[string]any{"ok": true}, nil
}
