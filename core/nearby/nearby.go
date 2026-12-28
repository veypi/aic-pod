// Package nearby 提供传输无关的近场发现、配置交付与附属设备中继。
// 发现方式不进入平台模型：所有直接设备与附属 Host 都统一走 /api/nc/ensure。
package nearby

import (
	"context"
	"fmt"
	"sync"

	"github.com/veypi/aic-pod/core/protocol"
)

// Device 是一次扫描发现的传输端点。DiscoveryID 是本次扫描内的临时句柄，
// DeviceUUID 只是设备幂等参考，不构成认证。
type Device struct {
	DiscoveryID string `json:"discovery_id"`
	Transport   string `json:"transport"`
	DeviceUUID  string `json:"device_uuid,omitempty"`
	Name        string `json:"name,omitempty"`
}

// Transport 用同一个物理通道完成发现和配置交付。
type Transport interface {
	Scan(context.Context) (<-chan Device, error)
	Open(context.Context, Device) (Channel, error)
}

type Channel interface {
	Exchange(context.Context, any, any) error
	Close() error
}

// NetworkConfig 只在写回设备时经过客户端配置通道，不进入平台数据库或日志。
type NetworkConfig struct {
	SSID     string `json:"ssid,omitempty"`
	Password string `json:"password,omitempty"`
}

type Hello struct {
	Protocol   string `json:"protocol"`
	DeviceUUID string `json:"device_uuid"`
	ClientName string `json:"client_name"`
	ClientType string `json:"client_type"`
	ClientOS   string `json:"client_os"`
}

// EnsureRequest 与平台 /api/nc/ensure 的请求一一对应。
type EnsureRequest struct {
	DeviceUUID      string `json:"device_uuid"`
	ClientID        string `json:"client_id,omitempty"`
	ClientName      string `json:"client_name"`
	ClientType      string `json:"client_type"`
	ClientOS        string `json:"client_os"`
	Credential      string `json:"credential"`
	LifetimeSeconds int64  `json:"lifetime_seconds"`
	ParentHostID    string `json:"parent_host_id,omitempty"`
}

type DeviceConnection struct {
	HostID     string `json:"host_id"`
	HostRef    string `json:"host_ref"`
	UID        string `json:"uid"`
	Credential string `json:"credential"`
	Reused     bool   `json:"reused,omitempty"`
}

// Platform 是登录客户端提供的统一设备注册接口，不包含发现或传输概念。
type Platform interface {
	EnsureDevice(context.Context, EnsureRequest) (*DeviceConnection, error)
}

type ConfigureRequest struct {
	Mode            string         `json:"mode"`
	ParentHostID    string         `json:"parent_host_id,omitempty"`
	LifetimeSeconds int64          `json:"lifetime_seconds,omitempty"`
	ServerOrigin    string         `json:"server_origin"`
	Network         *NetworkConfig `json:"network,omitempty"`
}

type Configured struct {
	HostID       string `json:"host_id"`
	HostRef      string `json:"host_ref"`
	UID          string `json:"uid"`
	Mode         string `json:"mode"`
	Credential   string `json:"credential,omitempty"`
	ParentHostID string `json:"parent_host_id,omitempty"`
}

// Service 是客户端近场发现与交付能力，不是平台特殊签钥路径。
type Service struct {
	Transport Transport
	Platform  Platform
	Relay     *Relay
}

func (s *Service) Scan(ctx context.Context) (<-chan Device, error) {
	if s == nil || s.Transport == nil {
		return nil, fmt.Errorf("nearby transport is not configured")
	}
	return s.Transport.Scan(ctx)
}

// Configure 在发现后的同一通道内执行 hello → 统一 ensure → apply。配置/刷新
// 故意不出示旧 credential，确保显式 TTL 会生成新 Key；日常有效凭证复用由各 Host
// 客户端自己的登录恢复逻辑处理。
func (s *Service) Configure(ctx context.Context, device Device, req ConfigureRequest) (*Configured, error) {
	if s == nil || s.Transport == nil || s.Platform == nil {
		return nil, fmt.Errorf("nearby service is not fully configured")
	}
	if req.Mode != protocol.NearbyOperationDirect && req.Mode != protocol.NearbyOperationAttached {
		return nil, fmt.Errorf("invalid nearby configuration mode")
	}
	if req.LifetimeSeconds < 0 {
		return nil, fmt.Errorf("device credential lifetime cannot be negative")
	}
	if req.Mode == protocol.NearbyOperationDirect && req.ParentHostID != "" {
		return nil, fmt.Errorf("direct device cannot have a relay parent")
	}
	if req.Mode == protocol.NearbyOperationAttached && (req.LifetimeSeconds != 0 || req.ParentHostID == "") {
		return nil, fmt.Errorf("attached device requires a relay parent and no platform credential lifetime")
	}
	channel, err := s.Transport.Open(ctx, device)
	if err != nil {
		return nil, err
	}
	keepOpen := false
	defer func() {
		if !keepOpen {
			_ = channel.Close()
		}
	}()

	var hello Hello
	if err = channel.Exchange(ctx, map[string]any{"protocol": protocol.NearbyProtocol, "op": "hello"}, &hello); err != nil {
		return nil, err
	}
	if hello.Protocol != protocol.NearbyProtocol || hello.DeviceUUID == "" {
		return nil, fmt.Errorf("invalid nearby hello response")
	}
	if device.DeviceUUID != "" && device.DeviceUUID != hello.DeviceUUID {
		return nil, fmt.Errorf("nearby device identity changed after discovery")
	}
	connection, err := s.Platform.EnsureDevice(ctx, EnsureRequest{
		DeviceUUID: hello.DeviceUUID, ClientID: hello.DeviceUUID,
		ClientName: hello.ClientName, ClientType: hello.ClientType, ClientOS: hello.ClientOS,
		Credential: "", LifetimeSeconds: req.LifetimeSeconds, ParentHostID: req.ParentHostID,
	})
	if err != nil {
		return nil, err
	}
	if connection.HostID == "" || connection.UID == "" || connection.Reused {
		return nil, fmt.Errorf("platform ensure returned an invalid device connection")
	}
	if req.Mode == protocol.NearbyOperationDirect && connection.Credential == "" {
		return nil, fmt.Errorf("direct device ensure is missing its device credential")
	}
	if req.Mode == protocol.NearbyOperationAttached && connection.Credential != "" {
		return nil, fmt.Errorf("attached device must not receive a platform credential")
	}
	var applied struct {
		OK bool `json:"ok"`
	}
	if err = channel.Exchange(ctx, map[string]any{
		"protocol": protocol.NearbyProtocol, "op": "apply", "server_origin": req.ServerOrigin,
		"credential": connection.Credential, "parent_host_id": req.ParentHostID, "network": req.Network,
	}, &applied); err != nil {
		return nil, err
	}
	if !applied.OK {
		return nil, fmt.Errorf("device rejected nearby configuration")
	}
	if req.Mode == protocol.NearbyOperationAttached {
		if s.Relay == nil {
			return nil, fmt.Errorf("nearby relay is not configured on the parent device")
		}
		if err = s.Relay.Attach(connection.HostID, channel); err != nil {
			return nil, err
		}
		keepOpen = true
	}
	return &Configured{
		HostID: connection.HostID, HostRef: connection.HostRef, UID: connection.UID,
		Mode: req.Mode, Credential: connection.Credential, ParentHostID: req.ParentHostID,
	}, nil
}

// Relay 是父设备上的附属设备路由表。平台签名信封已在 exec/host 验签，
// 这里只按已配置 HostID 找通道，不信任额外的路由参数。
type Relay struct {
	mu       sync.Mutex
	channels map[string]Channel
}

func (r *Relay) Attach(hostID string, channel Channel) error {
	if hostID == "" || channel == nil {
		return fmt.Errorf("nearby relay target and channel are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.channels == nil {
		r.channels = map[string]Channel{}
	}
	old := r.channels[hostID]
	r.channels[hostID] = channel
	if old != nil && old != channel {
		_ = old.Close()
	}
	return nil
}

func (r *Relay) Detach(hostID string) {
	r.mu.Lock()
	channel := r.channels[hostID]
	delete(r.channels, hostID)
	r.mu.Unlock()
	if channel != nil {
		_ = channel.Close()
	}
}

func (r *Relay) HandleNearbyNATS(ctx context.Context, request protocol.NatsRequest) protocol.Response {
	r.mu.Lock()
	channel := r.channels[request.HostID]
	r.mu.Unlock()
	if channel == nil {
		return protocol.Reply(protocol.NatsProtocol, request.Request.ID, nil,
			protocol.Fail("unavailable", "Attached device is not connected to this parent"))
	}
	var response protocol.Response
	if err := channel.Exchange(ctx, map[string]any{
		"protocol": protocol.NearbyProtocol, "op": "relay", "nats_request": request,
	}, &response); err != nil {
		return protocol.Reply(protocol.NatsProtocol, request.Request.ID, nil, err)
	}
	if response.Protocol != protocol.NatsProtocol || response.ID != request.Request.ID {
		return protocol.Reply(protocol.NatsProtocol, request.Request.ID, nil,
			protocol.Fail("internal", "Attached device returned an invalid response identity"))
	}
	return response
}
