// Package nearby 提供传输无关的近场发现、配置交付与附属设备中继。
// 顶级直连设备 Ensure 后 Issue 独立 Key；只有无联网/无客户端能力的附属设备只 Ensure。
package nearby

import (
	"context"
	"fmt"
	"sort"
	"strings"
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
	Protocol      string               `json:"protocol"`
	DeviceUUID    string               `json:"device_uuid"`
	ClientName    string               `json:"client_name"`
	ClientType    string               `json:"client_type"`
	ClientOS      string               `json:"client_os"`
	ClientVersion string               `json:"client_version,omitempty"`
	Version       string               `json:"version,omitempty"`
	Hostname      string               `json:"hostname,omitempty"`
	DeviceInfo    *protocol.DeviceInfo `json:"device_info,omitempty"`
}

// EnsureRequest 与平台 /api/link/ensure 的请求一一对应，只创建或复用 Host。
type EnsureRequest struct {
	DeviceUUID   string `json:"device_uuid"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	OS           string `json:"os"`
	ParentHostID string `json:"parent_host_id"`
}

// DeviceConnection 是 /api/link/ensure 的响应（不含设备 Key）。
type DeviceConnection struct {
	HostID  string `json:"host_id"`
	HostRef string `json:"host_ref"`
	UID     string `json:"uid"`
}

type IssueRequest struct {
	HostID     string `json:"host_id"`
	TTLSeconds int64  `json:"ttl_seconds"`
}

// IssuedCredential 是 /api/link/issue 的响应；Credential 为 <36位host_id>.<VBase四段>。
type IssuedCredential struct {
	HostID     string `json:"host_id"`
	HostRef    string `json:"host_ref"`
	UID        string `json:"uid"`
	KeyID      string `json:"key_id"`
	Version    uint64 `json:"version"`
	ExpiresAt  any    `json:"expires_at"`
	Credential string `json:"credential"`
}

// Platform 是登录客户端提供的注册与签发接口，不包含发现或传输概念。
type Platform interface {
	EnsureDevice(context.Context, EnsureRequest) (*DeviceConnection, error)
	IssueDeviceCredential(context.Context, IssueRequest) (*IssuedCredential, error)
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

// Configure 在发现后的同一通道内执行 hello → ensure → (顶级 Issue) → apply。
// direct 目标拿到独立稳定 Credential 后自行建立 NATS 连接；attached 目标只 Ensure，
// 不签发 Key、不建平台连接，通道保留在父客户端 Relay 表中按真实 host_id 转发。
func (s *Service) Configure(ctx context.Context, device Device, req ConfigureRequest) (*Configured, error) {
	if s == nil || s.Transport == nil || s.Platform == nil {
		return nil, fmt.Errorf("nearby service is not fully configured")
	}
	if req.Mode == protocol.NearbyOperationAttached {
		return nil, fmt.Errorf("attached devices are not available")
	}
	if req.Mode != protocol.NearbyOperationDirect {
		return nil, fmt.Errorf("invalid nearby configuration mode")
	}
	if req.LifetimeSeconds < 0 {
		return nil, fmt.Errorf("device credential lifetime cannot be negative")
	}
	if req.ParentHostID != "" {
		return nil, fmt.Errorf("direct device cannot have a relay parent")
	}
	channel, err := s.Transport.Open(ctx, device)
	if err != nil {
		return nil, err
	}
	defer func() { _ = channel.Close() }()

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
		DeviceUUID:   hello.DeviceUUID,
		Name:         firstNonEmpty(hello.ClientName, device.Name),
		Type:         firstNonEmpty(hello.ClientType, "device"),
		OS:           hello.ClientOS,
		ParentHostID: req.ParentHostID,
	})
	if err != nil {
		return nil, err
	}
	if connection == nil || connection.HostID == "" || connection.UID == "" {
		return nil, fmt.Errorf("platform ensure returned an invalid host")
	}

	credential := ""
	if req.Mode == protocol.NearbyOperationDirect {
		ttl := req.LifetimeSeconds
		if ttl == 0 {
			ttl = protocol.DefaultIssueTTLSeconds
		}
		issued, issueErr := s.Platform.IssueDeviceCredential(ctx, IssueRequest{HostID: connection.HostID, TTLSeconds: ttl})
		if issueErr != nil {
			return nil, issueErr
		}
		if issued == nil || (issued.HostID != "" && issued.HostID != connection.HostID) ||
			(issued.UID != "" && issued.UID != connection.UID) {
			return nil, fmt.Errorf("platform issue returned a mismatched host identity")
		}
		parsed, parseErr := protocol.ParseDeviceCredential(issued.Credential)
		if parseErr != nil || parsed.HostID != connection.HostID || parsed.UID != connection.UID {
			return nil, fmt.Errorf("direct device issue returned an invalid composite credential")
		}
		credential = connection.HostID + "." + parsed.Credential
	}
	var applied struct {
		Protocol string `json:"protocol"`
		OK       bool   `json:"ok"`
	}
	if err = channel.Exchange(ctx, map[string]any{
		"protocol": protocol.NearbyProtocol, "op": "apply", "server_origin": req.ServerOrigin,
		"credential": credential, "parent_host_id": req.ParentHostID, "network": req.Network,
	}, &applied); err != nil {
		return nil, err
	}
	if applied.Protocol != protocol.NearbyProtocol {
		return nil, fmt.Errorf("device returned invalid nearby apply protocol %q", applied.Protocol)
	}
	if !applied.OK {
		return nil, fmt.Errorf("device rejected nearby configuration")
	}
	return &Configured{
		HostID: connection.HostID, HostRef: connection.HostRef, UID: connection.UID,
		Mode: req.Mode, ParentHostID: req.ParentHostID,
	}, nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func capsFromHello(hostID string, hello Hello) *protocol.Caps {
	actions := []string{} // 未显式声明前不替附属设备宣称 fs 全集
	caps := &protocol.Caps{
		HostID:        hostID,
		ToolProtocols: []string{protocol.ToolProtocol},
		ClientVersion: firstNonEmpty(hello.ClientVersion, hello.Version),
		DeviceType:    hello.ClientType,
		Hostname:      firstNonEmpty(hello.Hostname, hello.ClientName),
		DeviceInfo:    hello.DeviceInfo,
		FS:            protocol.FSCaps{Actions: &actions},
	}
	if caps.DeviceInfo == nil && hello.ClientOS != "" {
		caps.DeviceInfo = &protocol.DeviceInfo{OS: hello.ClientOS}
	}
	return caps
}

func defaultAttachedCaps(hostID string) *protocol.Caps {
	actions := []string{}
	return &protocol.Caps{
		HostID:        hostID,
		ToolProtocols: []string{protocol.ToolProtocol},
		FS:            protocol.FSCaps{Actions: &actions},
	}
}

// Relay 是父设备上的附属设备路由表。平台签名信封已在 exec/host 验签，
// 这里只按已配置 HostID 找通道，不信任额外的路由参数，也绝不在父设备本机执行。
type Relay struct {
	mu       sync.Mutex
	channels map[string]Channel
	caps     map[string]protocol.Caps
	states   map[string]string
}

func (r *Relay) Attach(hostID string, channel Channel) error {
	return r.AttachWithCaps(hostID, channel, nil)
}

func (r *Relay) AttachWithCaps(hostID string, channel Channel, caps *protocol.Caps) error {
	if hostID == "" || channel == nil {
		return fmt.Errorf("nearby relay target and channel are required")
	}
	r.mu.Lock()
	if r.channels == nil {
		r.channels = map[string]Channel{}
		r.caps = map[string]protocol.Caps{}
		r.states = map[string]string{}
	}
	old := r.channels[hostID]
	r.channels[hostID] = channel
	copied := *defaultAttachedCaps(hostID)
	if caps != nil {
		copied = *caps
	}
	copied.HostID = hostID
	r.caps[hostID] = copied
	r.states[hostID] = "ready"
	r.mu.Unlock()
	if old != nil && old != channel {
		_ = old.Close()
	}
	return nil
}

// SetState 更新已挂载通道的状态；未挂载的 host_id 不会进入路由表或 presence。
func (r *Relay) SetState(hostID, state string) {
	if strings.TrimSpace(state) == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.channels[hostID]; ok {
		r.states[hostID] = state
	}
}

func (r *Relay) Detach(hostID string) {
	r.mu.Lock()
	channel := r.channels[hostID]
	delete(r.channels, hostID)
	delete(r.caps, hostID)
	delete(r.states, hostID)
	r.mu.Unlock()
	if channel != nil {
		_ = channel.Close()
	}
}

// Close 关闭全部附属通道并清空 presence；用于退出、切服和客户端停止。
func (r *Relay) Close() {
	r.mu.Lock()
	channels := r.channels
	r.channels = nil
	r.caps = nil
	r.states = nil
	r.mu.Unlock()
	for _, channel := range channels {
		_ = channel.Close()
	}
}

// AttachedPresence 只遍历当前真实 Relay 表中的通道，供父客户端 presence 上报。
func (r *Relay) AttachedPresence() []protocol.AttachedPresence {
	out := make([]protocol.AttachedPresence, 0)
	if r == nil {
		return out
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ids := make([]string, 0, len(r.channels))
	for hostID := range r.channels {
		ids = append(ids, hostID)
	}
	sort.Strings(ids)
	for _, hostID := range ids {
		copied := r.caps[hostID]
		copied.HostID = hostID
		state := r.states[hostID]
		if state == "" {
			state = "ready"
		}
		out = append(out, protocol.AttachedPresence{HostID: hostID, State: state, Caps: &copied})
	}
	return out
}

func (r *Relay) HandleNearbyNATS(ctx context.Context, request protocol.NatsRequest) protocol.Response {
	r.mu.Lock()
	channel := r.channels[request.HostID]
	r.mu.Unlock()
	if channel == nil {
		return protocol.Reply(protocol.ToolProtocol, request.Request.ID, nil,
			protocol.Fail("unavailable", "Attached device is not connected to this parent"))
	}
	var envelope struct {
		Protocol string             `json:"protocol"`
		Response *protocol.Response `json:"response"`
	}
	if err := channel.Exchange(ctx, map[string]any{
		"protocol": protocol.NearbyProtocol, "op": "relay", "nats_request": request,
	}, &envelope); err != nil {
		r.Detach(request.HostID)
		return protocol.Reply(protocol.ToolProtocol, request.Request.ID, nil, err)
	}
	if envelope.Protocol != protocol.NearbyProtocol || envelope.Response == nil ||
		envelope.Response.Protocol != protocol.ToolProtocol || envelope.Response.ID != request.Request.ID {
		return protocol.Reply(protocol.ToolProtocol, request.Request.ID, nil,
			protocol.Fail("internal", "Attached device returned an invalid response envelope"))
	}
	return *envelope.Response
}
