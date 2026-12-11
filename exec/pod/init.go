// Copyright (C) 2025 veypi <i@veypi.com>
// Distributed under terms of the MIT license.

// Package pod 是执行层（exec/）的装配入口：host 会话装配（Start/Stop）。
// 目录结构（2026-12-10 四层搬迁后）：
//
//	core/cfg       配置中心：Options + Global、授权快照、Version/DeviceType 二进制身份、日志文件写入
//	core/protocol  线上契约：工具请求/响应、FS 数据面、NATS/RTC 信封、路径与凭证
//	core/creds     凭据：设备凭据（执行层与 CLI 交互层共用）
//	exec/          执行层：pod（装配）、host（设备运行时）、execution（vsh 执行编排）、
//	              fsx（fs 工具层）、hostfs（文件数据面）、mcpx（MCP 连接）、vtools（服务登记）、
//	              rtc、indexer、gitx、sshx、imageutil、walkrules
//	interact/      交互层内核：会话客户端 + SSE + 终端 REPL（与执行层正交）
//	cmd/aic/       命令行入口（aic）：交互层（REPL）+ 生命周期命令 + 设置面
//	desktop/       Electron 壳（main.js + preload.js）：Chromium 窗口 + Go 后端子进程
//
// 本地不监听任何端口（2026-09-22 去本地管理 API / code / 端口文件握手）：
// 设置面 = config.yaml（Go 侧 flags 原子写），Electron 设置窗口经 IPC spawn
// `aic config|bind|unbind` 子命令读写；变更生效 = 重启后端子进程。
package pod

import (
	"runtime/debug"
	"strings"
	"time"

	"github.com/veypi/aic-pod/core/cfg"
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
// 内容索引移除后仍保留这一保险丝，覆盖命令表、MCP 连接、执行缓冲与
// GC 余量。上限是软限：堆逼近时 Go 更积极地 GC，不是硬杀。
const MemoryLimit = 3 << 30

// Start 启动 host 会话：已绑定（key 非空）自动连接平台，未绑定仅提示。
func Start() error {
	cfg.Global.Normalize()
	logv.WithNoCaller.Info().Msgf("working on: %s", cfg.Global.WorkDir)
	// 堆软上限：堆逼近上限时 GC 更积极，不让 pod 吃穿整机内存。
	if old := debug.SetMemoryLimit(MemoryLimit); old > 0 {
		logv.Info().Msgf("memory limit set to %d MiB (was %d MiB)", MemoryLimit>>20, old>>20)
	}
	// 已绑定 → 自动连接 host（失败按指数退避后台重试，不阻断启动）
	if cfg.Global.Key != "" {
		if err := host.Start(*cfg.Global); err != nil {
			logv.Warn().Msgf("auto start host failed: %v (retrying with backoff)", err)
			noteStartFailureFn(*cfg.Global, err, true)
			go retryHostStart(cfg.Global)
		}
	}
	return nil
}

// Stop 停止 host 会话（应用退出时调用）。
func Stop() {
	host.Stop()
}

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
// 退避重试期间把「未连接 + 原因（重试中）」落盘，桌面据此显示真实状态
// （2026-09-23「重连假成功」修复）。
var noteStartFailureFn = host.NoteStartFailure

// retryHostStart 在后台按指数退避重试 host 启动。
func retryHostStart(o *cfg.Options) {
	retryHostStartWith(o, hostStartFn, time.Sleep, hostRetryInitial, hostRetryMax)
}

func retryHostStartWith(o *cfg.Options, start func(cfg.Options) error, sleep func(time.Duration), initial, max time.Duration) {
	delay := initial
	for {
		sleep(delay)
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
	delay *= 2
	if delay > max {
		return max
	}
	return delay
}
