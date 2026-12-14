// Package opaque 提供原生登录用的 OPAQUE 运行时：WASM 与桥脚本随包分发，
// 登录从不从平台下载可执行代码（见 README.md）。
package opaque

import "embed"

// Files 是运行时资产：opaque.wasm / wasm_exec.js / opaque-bridge.js。
// 入口页由 gui 侧提供（它负责从同源 scheme 取 WASM 并装载）。
//
//go:embed opaque.wasm wasm_exec.js opaque-bridge.js
var Files embed.FS
