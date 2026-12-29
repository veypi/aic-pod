//go:build aic_desktop && darwin && arm64

package cuares

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCuaNativeHelperResourceOwnership(t *testing.T) {
	if !packageResource("bin/cua_sck", "cua") {
		t.Fatal("cua_sck should be released into cua package")
	}
	if packageResource("bin/cua_sck", "browser") {
		t.Fatal("cua_sck must never be released into browser package")
	}
}

func TestReleaseBrowserLayout(t *testing.T) {
	dir := t.TempDir()
	released, err := Release(dir, "browser")
	if err != nil || !released {
		t.Fatalf("Release(browser) = %t, %v", released, err)
	}
	info, err := os.Stat(filepath.Join(dir, "bin", "browser"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("browser launcher = %v, %v", info, err)
	}
	for _, p := range []string{"aic_cua", "bin/cua", "bin/cua_cast"} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("browser package received CUA resource %s", p)
		}
	}
}

// TestReleaseLayout 释放布局：驱动与启动器必须在包根（不是平台子目录）。
func TestReleaseLayout(t *testing.T) {
	dir := t.TempDir()
	released, err := Release(dir, "cua")
	if err != nil {
		t.Fatal(err)
	}
	if !released {
		t.Fatal("expected resources released")
	}
	for _, p := range []string{"aic_cua/cua-driver", "bin/cua", "bin/cua_cast", "bin/cua_sck"} {
		info, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Errorf("%s not released at package root: %v", p, err)
			continue
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s is not executable: %v", p, info.Mode())
		}
	}
	// cua-driver 0.88.0 起上游不再发布独立光标主题二进制，不随包分发。
	if _, err := os.Stat(filepath.Join(dir, "aic_cua", "cua-cursor-theme")); !os.IsNotExist(err) {
		t.Errorf("retired cua-cursor-theme should not be bundled: %v", err)
	}
	for _, p := range []string{"aic_cua/LICENSE", "aic_cua/THIRD_PARTY_NOTICES.md"} {
		info, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Errorf("%s not released: %v", p, err)
			continue
		}
		if info.Mode().Perm() != 0o644 {
			t.Errorf("%s document mode = %v", p, info.Mode())
		}
	}
	// 老版本若已留下 0444，再次定版必须修复，而不只是新建时权限正确。
	driver := filepath.Join(dir, "aic_cua", "cua-driver")
	if err := os.Chmod(driver, 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := Release(dir, "cua"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(driver); err != nil {
		t.Error(err)
	} else if info.Mode().Perm() != 0o755 {
		t.Errorf("driver mode after re-release = %v", info.Mode())
	}
	// 不应有平台子目录残留（embed/<平台> 前缀必须剥掉）。
	if _, err := os.Stat(filepath.Join(dir, "darwin-arm64")); !os.IsNotExist(err) {
		t.Errorf("platform subdirectory should not exist at package root")
	}
}
