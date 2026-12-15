//go:build darwin

package gui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/veypi/aic-pod/core/cfg"
	"github.com/veypi/vigo/logv"
)

// installCLI 把 .app 内的可执行文件软链到 <状态根>/bin/aic。
//
// macOS 没有 Windows 那种 GUI / console 子系统之分：.app 里的程序在终端里跑 stdout
// 照常，所以桌面版与命令行可以是同一份二进制——软链即可，不必复制、不必内嵌，
// 版本也永远跟桌面版一致。用户在终端用 aic 前需要把 <状态根>/bin 加进 PATH
// （GUI 进程拿不到用户 shell 的 PATH，这里不替用户改 shell 配置）。
func installCLI() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir, err := cfg.StateDir()
	if err != nil {
		return
	}
	link := filepath.Join(dir, "bin", "aic")
	changed, err := installCLISymlink(exe, link)
	if err != nil {
		logv.Warn().Msgf("命令行软链未安装（%s）：%v", link, err)
		return
	}
	if changed {
		logv.Info().Msgf("命令行已链接：%s → %s（把 %s 加入 PATH 后即可在终端使用 aic）", link, exe, filepath.Dir(link))
	}
}

// installCLISymlink 让 link 指向 .app 内的 exe。返回 changed 表示这次有写动作。
// 不在 .app 里运行（开发态裸二进制、纯 CLI 安装）时不做任何事；
// 用户自己放的同名普通文件不覆盖，报错由调用方记日志。
func installCLISymlink(exe, link string) (bool, error) {
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if !strings.Contains(filepath.ToSlash(exe), ".app/Contents/MacOS/") {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return false, err
	}
	target, err := os.Readlink(link)
	switch {
	case err == nil:
		if target == exe {
			return false, nil // 已经是我们要的软链
		}
		// 旧软链（换过安装位置 / 旧版本路径）：更新。只动软链，不碰普通文件。
		if err := os.Remove(link); err != nil {
			return false, err
		}
	case errors.Is(err, fs.ErrNotExist):
		// 还没有，建。
	default:
		// 存在但不是软链（用户自己的 aic），或读不动：不覆盖。
		if _, statErr := os.Lstat(link); statErr == nil {
			return false, fmt.Errorf("已存在且不是本应用创建的软链，保留不动")
		}
		return false, err
	}
	if err := os.Symlink(exe, link); err != nil {
		return false, err
	}
	return true, nil
}
