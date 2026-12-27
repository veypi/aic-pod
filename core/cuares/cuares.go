// Package cuares 桌面版内嵌的初始设备资源（cua-driver 与预装启动器）。
//
// 桌面版（mac/linux/windows，构建 tag aic_desktop）把资源 go:embed 进 exe，
// 单二进制即可执行；运行时 Release 到包目录（cua-driver 是独立进程的二进制，
// 必须落盘才能 exec）。CLI（无 aic_desktop tag）不内嵌资源，Release 返回 false。
package cuares

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Release 把属于 id 的内嵌资源释放到包目录 pkgRoot。browser 只接收 bin/browser；
// cua 接收 bin/cua、bin/cua_cast、bin/cua_sck 与 aic_cua 驱动，绝不把一个包的资源铺进另一个包。
// 返回是否释放了资源（CLI 无内嵌资源时返回 false）。
func Release(pkgRoot, id string) (bool, error) {
	root := platformDir()
	if root == "" {
		return false, nil // CLI：无内嵌资源
	}
	released := false
	err := fs.WalkDir(Resources, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, root+"/")
		if !packageResource(rel, id) {
			return nil
		}
		target := filepath.Join(pkgRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		data, err := Resources.ReadFile(path)
		if err != nil {
			return err
		}
		// embed.FS 的文件统一是 0444，不能沿用；可执行资源必须显式恢复执行位。
		mode := resourceMode(rel)
		// 老版本可能留下 0444：先恢复可写/可执行，否则第二次定版连覆盖都会 EACCES。
		if err := os.Chmod(target, mode); err != nil && !os.IsNotExist(err) {
			return err
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return err
		}
		if err := os.Chmod(target, mode); err != nil {
			return err
		}
		released = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return released, nil
}

func packageResource(rel, id string) bool {
	switch id {
	case "browser":
		return rel == "bin/browser" || rel == "bin/browser.exe"
	case "cua":
		return strings.HasPrefix(rel, "aic_cua/") || rel == "bin/cua" || rel == "bin/cua.exe" ||
			rel == "bin/cua_cast" || rel == "bin/cua_cast.exe" || rel == "bin/cua_sck"
	default:
		return false
	}
}

func resourceMode(rel string) os.FileMode {
	base := filepath.Base(rel)
	if base == "LICENSE" || base == "THIRD_PARTY_NOTICES.md" {
		return 0o644
	}
	if strings.HasPrefix(rel, "bin/") || strings.HasPrefix(rel, "aic_cua/") {
		return 0o755
	}
	return 0o644
}

// platformDir 返回内嵌资源的平台根目录（如 embed/windows-amd64）；CLI（无内嵌资源）返回 ""。
// go:embed embed/<平台> 会保留 embed/ 前缀，Resources 的结构是 embed/<平台>/{aic_cua,bin}，
// 本函数返回完整的 embed/<平台>，Release 据此剥掉前缀释放为 pkgRoot/{aic_cua,bin}。
func platformDir() string {
	entries, err := Resources.ReadDir(".")
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// e = "embed"（go:embed 的前缀）；取其下的平台目录（darwin-arm64 / windows-amd64 / ...）。
		sub, err := Resources.ReadDir(e.Name())
		if err != nil {
			return ""
		}
		for _, s := range sub {
			if s.IsDir() {
				return e.Name() + "/" + s.Name()
			}
		}
	}
	return ""
}
