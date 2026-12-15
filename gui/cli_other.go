//go:build !darwin

package gui

// installCLI 只在 macOS 有意义：.app 里的可执行文件在终端里直接能当命令行用，
// 软链到 <状态根>/bin/aic 即可。Windows / Linux 的桌面版与命令行是不同产物，
// 不做软链（Windows 桌面版是 GUI 子系统，兼任不了命令行）。
func installCLI() {}
