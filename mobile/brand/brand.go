// Package brand 提供品牌资产。logo.svg 是唯一真源，PNG 由 render_ivec_mono.py 导出。
package brand

import _ "embed"

// TrayIcon 是托盘 / 菜单栏图标：纯黑标记 + 透明底（macOS 按模板图着色）。
//
//go:embed ivec-tray-128.png
var TrayIcon []byte

// AppIcon 是应用图标（macOS Dock、窗口标题栏 / 任务栏）。
//
//go:embed ivec-desktop-icon-512.png
var AppIcon []byte
