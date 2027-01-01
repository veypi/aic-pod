package host

import (
	"fmt"
	"strings"
	"sync"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/vigo/logv"
)

// host 会话生命周期（进程单例，cli/desktop 同一套）。
// 日志统一走 vigo/logv（不建自有日志系统），get_log 读 logv 落盘的日志文件。
var (
	rtMu               sync.Mutex
	rtClient           *Client
	runtimeNearbyRelay NearbyRelayHandler
	sessionProvider    func() *SessionAuth
	runtimeUIHandler   UICommandHandler
)

// SetSessionAuthProvider 注入进程内登录会话身份源（GUI 模式用 Cookie/access token 换取
// NATS ticket，不落盘静态 Key）。非空时 `pod.StartHost` 可在无静态 `key` 下启动 host。
func SetSessionAuthProvider(p func() *SessionAuth) {
	rtMu.Lock()
	defer rtMu.Unlock()
	sessionProvider = p
}

// HasSessionAuthProvider 报告是否配置了会话身份源。
func HasSessionAuthProvider() bool {
	rtMu.Lock()
	defer rtMu.Unlock()
	return sessionProvider != nil
}

// SetRuntimeUICommandHandler 设置进程内界面命令桥（GUI 工作区 WebView 执行器）。
func SetRuntimeUICommandHandler(h UICommandHandler) {
	rtMu.Lock()
	defer rtMu.Unlock()
	runtimeUIHandler = h
	if rtClient != nil {
		rtClient.SetUICommandHandler(h)
	}
}

type connectClientFunc func(Options) (*Client, error)

// Start 启动 host 会话：有静态 key 走静态设备会话；无静态 key 但有会话身份源时走登录会话模式。
func Start(o cfg.Options) error {
	if strings.TrimSpace(o.Key) != "" {
		return StartWithKey(o, o.Key)
	}
	rtMu.Lock()
	provider := sessionProvider
	uiHandler := runtimeUIHandler
	rtMu.Unlock()
	if provider == nil {
		return fmt.Errorf("key is empty — bind a device first")
	}
	session := provider()
	if session == nil {
		return fmt.Errorf("session auth is not available (signed out)")
	}
	opts, err := optionsOf(o, cfg.DeviceType, cfg.Version, func(format string, args ...any) {
		logv.WithNoCaller.Info().Msgf(format, args...)
	})
	if err != nil {
		return err
	}
	opts.Session = session
	opts.UICommandHandler = uiHandler
	opts.NearbyRelay = currentNearbyRelay()
	return StartOptions(opts)
}

// CurrentClient 返回进程内当前运行的 host Client（未启动或未登录时为 nil）。
// 供同进程原生桥（gui）把本机 WebView 的调用交给这个客户端 host。
func CurrentClient() *Client {
	rtMu.Lock()
	defer rtMu.Unlock()
	return rtClient
}

// Running 报告 host 会话是否已在运行（进程内唯一 Client 存在）。
func Running() bool {
	rtMu.Lock()
	defer rtMu.Unlock()
	return rtClient != nil
}

// SetNearbyRelay 注册进程级附属设备路由；已运行 Client 与后续 cfg 启动共用同一实例。
// nil 只移除路由能力，不替上层关闭其通道（GUI 退出/切服会显式 Close Relay）。
func SetNearbyRelay(relay NearbyRelayHandler) {
	rtMu.Lock()
	defer rtMu.Unlock()
	runtimeNearbyRelay = relay
	if rtClient != nil {
		rtClient.optsMu.Lock()
		rtClient.opts.NearbyRelay = relay
		rtClient.optsMu.Unlock()
	}
}

func currentNearbyRelay() NearbyRelayHandler {
	rtMu.Lock()
	defer rtMu.Unlock()
	return runtimeNearbyRelay
}

// StartWithKey 用给定设备凭证启动 Host（凭证由 core/creds 提供），沿用本机工作区、
// 权限与传输设置。
func StartWithKey(o cfg.Options, key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("key is empty — ensure the device first")
	}
	opts, err := optionsOf(o, cfg.DeviceType, cfg.Version, func(format string, args ...any) {
		logv.WithNoCaller.Info().Msgf(format, args...)
	})
	if err != nil {
		return err
	}
	opts.Key = key
	opts.NearbyRelay = currentNearbyRelay()
	rtMu.Lock()
	opts.UICommandHandler = runtimeUIHandler
	rtMu.Unlock()
	return StartOptions(opts)
}

// StartOptions 以明确的静态配置启动进程内唯一 Client。
func StartOptions(opts Options) error {
	return startOptions(opts, Connect)
}

func startOptions(opts Options, connect connectClientFunc) error {
	rtMu.Lock()
	defer rtMu.Unlock()
	if rtClient != nil {
		return fmt.Errorf("host already running")
	}
	c, err := connect(opts)
	if err != nil {
		noteOptionsFailure(opts, err)
		return err
	}
	rtClient = c
	return nil
}

// Stop 停止 host 会话（状态落盘为未连接：桌面据此看到「未连接」而不是残留的已连接）。
func Stop() {
	rtMu.Lock()
	defer rtMu.Unlock()
	stopRuntimeClientLocked()
}

func stopRuntimeClientLocked() {
	if rtClient == nil {
		return
	}
	id, version := rtClient.hostID, rtClient.options().Version
	_ = rtClient.Close()
	rtClient = nil
	writeState(State{Connected: false, HostID: id, Version: version, LastError: "host session stopped"})
}

func noteOptionsFailure(opts Options, err error) {
	if err == nil {
		return
	}
	hostID := ""
	if identity, identityErr := identityFromOptions(opts); identityErr == nil {
		hostID = identity.hostID
	}
	writeState(State{HostID: hostID, Version: opts.Version, LastError: err.Error()})
}
