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
)

type connectClientFunc func(Options) (*Client, error)

// Start 启动静态设备会话（凭证来自 config.yaml）。
func Start(o cfg.Options) error {
	if strings.TrimSpace(o.Key) == "" {
		return fmt.Errorf("key is empty — bind a device first")
	}
	return StartWithKey(o, o.Key)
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
