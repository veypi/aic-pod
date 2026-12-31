// Copyright (C) 2025 veypi <i@veypi.com>
// Distributed under terms of the MIT license.

// Package pod 是执行层（exec/）的装配入口：host 会话装配（Start / Stop）。
// 目录结构：
//
//	core/cfg       配置中心：Options + Global、授权快照、Version/DeviceType 二进制身份、日志文件写入
//	core/protocol  线上契约：工具请求/响应、FS 数据面、NATS/RTC 信封、路径与凭证
//	core/creds     设备凭证状态的唯一所有者：Current / Bind / Clear / Derive
//	exec/          执行层：pod（装配）、host（设备运行时）、execution（vsh 执行编排）、
//	              fsx（fs 工具层）、hostfs（文件数据面）、mcpx（MCP 连接）、vtools（服务登记）、
//	              rtc、gitx、sshx、imageutil、walkrules
//	interact/      交互层内核：会话客户端 + SSE + 内联终端 TUI（与执行层正交）
//	gui/           桌面界面：MyGo 窗口，与执行层同进程（aic start 的 GUI 形态）
//	cmd/aic/       命令行入口（aic）：生命周期命令 + 设置面 + 内联终端 TUI
//	build/         MyGo 签名资源与固定版本 CUA 下载脚本
//
// 本地不监听任何端口：设置面 = config.yaml（Go 侧 flags 原子写）；变更生效 = 重启执行层。
package pod

import (
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/aic-pod/core/creds"
	"github.com/veypi/aic-pod/exec/host"
	"github.com/veypi/vigo/logv"
)

// MemoryLimit 是 pod 自身的堆软上限（Go 内存限制，不是硬上限）。
//
// pod 是常驻设备端进程，与用户的其他程序同机。2026-11-29 实测：桌面端
// 内嵌 pod 因常驻索引 + 事件风暴吃到 112GB，把整机 64GB 的内存与
// 40GB 的 swap 全耗尽，桌面客户端乃至整机卡死。设软上限后，堆逼近
// 上限时 Go 会更积极地 GC（而不是无限增长把整机拖垮）。
//
// 索引移除后仍保留这一保险丝，覆盖命令表、MCP 连接、执行缓冲与
// GC 余量。上限是软限：堆逼近时 Go 更积极地 GC，不是硬杀。
const MemoryLimit = 3 << 30

// host 启停状态：StartHost 可反复调用（登录后派生凭证、凭证轮换、登出后再登录），
// 用 hostMu 串行化；hostGen 让 StopHost 之前发起的退避重试循环过期。
var (
	hostMu       sync.Mutex
	hostGen      uint64
	hostStarting bool
)

// Start 启动执行层：有设备凭证就连接平台，没有就只落状态快照、等凭证。
func Start() error {
	cfg.Global.Normalize()
	logv.WithNoCaller.Info().Msgf("working on: %s", cfg.Global.WorkDir)
	// 堆软上限：堆逼近上限时 GC 更积极，不让 pod 吃穿整机内存。
	if old := debug.SetMemoryLimit(MemoryLimit); old > 0 {
		logv.Info().Msgf("memory limit set to %d MiB (was %d MiB)", MemoryLimit>>20, old>>20)
	}
	// 启动即落状态快照：未绑定 / 连接中的实例也要能被 aic status / stop 发现。
	host.MarkStarted(*cfg.Global)
	StartHost()
	return nil
}

// StartHost 用当前设备凭证起 host 会话；没有凭证、已在运行或正在重试时什么都不做。
func StartHost() {
	hostMu.Lock()
	defer hostMu.Unlock()
	key := creds.Current()
	if (key == "" && !host.HasSessionAuthProvider()) || host.Running() || hostStarting {
		return
	}
	o := *cfg.Global
	o.Key = key
	if host.HasSessionAuthProvider() {
		o.Key = "" // 登录会话模式优先：不让 config.yaml 残留静态 Key 抢走会话分支
	}
	if err := host.Start(o); err != nil {
		logv.Warn().Msgf("auto start host failed: %v (retrying with backoff)", err)
		noteStartFailureFn(o, err, true)
		hostStarting = true
		go retryHostStart(cfg.Global, hostGen)
		return
	}
	hostStarting = false
}

// StopHost 停掉 host 会话并让在途的退避重试过期（登出 / 换账号 / 凭证失效时用）。
func StopHost() {
	hostMu.Lock()
	hostGen++
	hostStarting = false
	hostMu.Unlock()
	host.Stop()
}

// Stop 停止执行层（应用退出时调用）。
func Stop() { StopHost() }

// ---- auto-start 退避重试 ----
//
// 初次连接失败多为暂时性错误（平台重启间隙、NATS 槽位未及时释放、网络未就绪），
// 应退避重试而非只尝试一次：host 是常驻服务，平台随时可能恢复。
// 初始 5s，指数翻倍，上限 5min，无限重试直到成功或遇到永久错误。

const (
	hostRetryInitial = 5 * time.Second
	hostRetryMax     = 5 * time.Minute
)

// hostStartFn 可注入（测试替身），生产实现为 host.Start。
var hostStartFn = host.Start

// noteStartFailureFn 可注入（测试替身），生产实现为 host.NoteStartFailure：
// 退避重试期间把「未连接 + 原因（重试中）」落盘，界面据此显示真实状态
// （2026-09-23「重连假成功」修复）。
var noteStartFailureFn = host.NoteStartFailure

// retryHostStart 退避重试到连上或遇到永久错误；gen 已过期（被 StopHost）即放弃。
func retryHostStart(o *cfg.Options, gen uint64) {
	stale := func() bool {
		hostMu.Lock()
		defer hostMu.Unlock()
		return hostGen != gen
	}
	retryHostStartWith(o, hostStartFn, time.Sleep, hostRetryInitial, hostRetryMax, stale)
	hostMu.Lock()
	if hostGen == gen {
		hostStarting = false
	}
	hostMu.Unlock()
}

func retryHostStartWith(o *cfg.Options, start func(cfg.Options) error, sleep func(time.Duration), initial, max time.Duration, stale func() bool) {
	delay := initial
	for {
		sleep(delay)
		if stale() {
			return
		}
		if err := start(*o); err != nil {
			if isPermanentStartErr(err) {
				logv.Warn().Msgf("auto start host aborted: %v", err)
				noteStartFailureFn(*o, err, false)
				return
			}
			logv.Warn().Msgf("auto start host failed: %v (retry in %v)", err, delay)
			noteStartFailureFn(*o, err, true)
			delay = nextRetryDelay(delay, max)
			continue
		}
		logv.Info().Msg("auto start host connected after retry")
		return
	}
}

// isPermanentStartErr 判定无需重试的启动错误：凭证缺失/格式非法（key 解析在
// Client.Connect 内，格式错不会因重试而变好）、已被其他路径启动。
// 注意：Authorization Violation 不在此列——槽位未释放也会报该错（暂时性），
// 与凭证被吊销无法在初次连接阶段区分，只能退避重试。
func isPermanentStartErr(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "key is empty") ||
		strings.Contains(s, "invalid credential key") || // 含 "invalid credential key version"
		strings.Contains(s, "already running")
}

// nextRetryDelay 指数退避：翻倍，封顶 max。
func nextRetryDelay(delay, max time.Duration) time.Duration {
	if delay > max/2 {
		return max
	}
	return delay * 2
}
