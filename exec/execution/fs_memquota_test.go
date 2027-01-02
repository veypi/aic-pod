package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	gbfs "github.com/veypi/vsh/fs"
)

func TestUFSMemQuotaBoundsWritesAndRefundsOnFree(t *testing.T) {
	t.Parallel()
	backing := newTestBacking(t)
	fsys, err := NewUFSAdapter(UFSAdapterConfig{
		Backing:     backing,
		MemPrefixes: []string{"/dev", "/proc"},
		MemMaxBytes: 1024,
		JailRoots:   []string{"/u/u1"},
		NewFilePerm: 0o644,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	writeNew := func(path string, n int) (int, error) {
		f, err := fsys.OpenFile(ctx, path, os.O_WRONLY|os.O_CREATE, 0o644)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		return f.Write(make([]byte, n))
	}

	if _, err := writeNew("/dev/a", 600); err != nil {
		t.Fatalf("write /dev/a 600 = %v", err)
	}
	// 跨前缀共享同一配额池：/dev 用 600 后，/proc 再写 500 超出 1024，必须被拒。
	n, err := writeNew("/proc/b", 500)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("write /proc/b 500 err = %v, want ENOSPC", err)
	}
	if n != 0 {
		t.Fatalf("rejected write returned n=%d, want 0", n)
	}

	// 失败写未预留假增量：400 字节应成功（合计 1000 <= 1024）。
	if n, err := writeNew("/proc/b", 400); err != nil || n != 400 {
		t.Fatalf("write /proc/b 400 = (%d, %v)", n, err)
	}
	// 原地覆盖已有字节（增量 0）在满配额附近也应允许。
	f, err := fsys.OpenFile(ctx, "/proc/b", os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := f.Write(make([]byte, 400)); err != nil || n != 400 {
		t.Fatalf("in-place overwrite = (%d, %v)", n, err)
	}
	_ = f.Close()

	// Remove 释放额度。
	if err := fsys.Remove(ctx, "/dev/a", false); err != nil {
		t.Fatal(err)
	}
	if _, err := writeNew("/dev/c", 500); err != nil {
		t.Fatalf("write after Remove = %v", err)
	}

	// O_TRUNC 释放旧文件体积。
	tf, err := fsys.OpenFile(ctx, "/dev/c", os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_ = tf.Close()
	if _, err := writeNew("/proc/d", 600); err != nil {
		t.Fatalf("write after truncate = %v", err)
	}
}

func TestUFSMemQuotaConcurrentWritersRespectLimit(t *testing.T) {
	t.Parallel()
	backing := newTestBacking(t)
	fsys, err := NewUFSAdapter(UFSAdapterConfig{
		Backing:     backing,
		MemPrefixes: []string{"/dev"},
		MemMaxBytes: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var enospcCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "/dev/f" + string(rune('0'+i/10)) + string(rune('0'+i%10))
			f, err := fsys.OpenFile(ctx, name, os.O_WRONLY|os.O_CREATE, 0o644)
			if err != nil {
				t.Errorf("OpenFile %s: %v", name, err)
				return
			}
			defer f.Close()
			_, werr := f.Write(make([]byte, 1024))
			if errors.Is(werr, syscall.ENOSPC) {
				enospcCount.Add(1)
			} else if werr != nil {
				t.Errorf("Write %s: %v", name, werr)
			}
		}(i)
	}
	wg.Wait()
	if enospcCount.Load() == 0 {
		t.Fatal("expected at least one ENOSPC under 16x1024 concurrent writes with 4096 limit")
	}
	u := fsys.(*ufsAdapter)
	mq := u.mem.(*memQuotaFS)
	mq.mu.Lock()
	defer mq.mu.Unlock()
	if mq.used > mq.limit || mq.used < 0 {
		t.Fatalf("accounted used = %d, limit = %d", mq.used, mq.limit)
	}
	sum := int64(0)
	for path, sz := range mq.sizes {
		sum += sz
		fi, err := u.mem.Stat(ctx, path)
		if err != nil {
			t.Fatalf("Stat %s: %v", path, err)
		}
		if fi.Size() != sz {
			t.Fatalf("accounted size for %s = %d, actual = %d", path, sz, fi.Size())
		}
	}
	if sum != mq.used {
		t.Fatalf("sum(sizes) = %d, used = %d", sum, mq.used)
	}
}

func TestUFSMkdirAllOutsideJailDoesNotPreStatBacking(t *testing.T) {
	t.Parallel()
	backing := newTestBacking(t)
	if err := backing.MkdirAll("/outside-existing", 0o755); err != nil {
		t.Fatal(err)
	}
	fsys, err := NewUFSAdapter(UFSAdapterConfig{
		Backing:   backing,
		JailRoots: []string{"/u/u1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	err = fsys.MkdirAll(context.Background(), "/outside-existing", 0o755)
	if !errors.Is(err, ErrOutsideJail) {
		t.Fatalf("MkdirAll outside jail = %v, want ErrOutsideJail", err)
	}
}

func assertMemQuotaConsistent(t *testing.T, ctx context.Context, base gbfs.FileSystem, mq *memQuotaFS) {
	t.Helper()
	mq.mu.Lock()
	defer mq.mu.Unlock()
	sum := int64(0)
	for key, sz := range mq.sizes {
		sum += sz
		fi, err := base.Stat(ctx, key)
		if err != nil {
			t.Fatalf("tracked key %s missing from underlying fs: %v", key, err)
		}
		if fi.Size() != sz {
			t.Fatalf("sizes[%q] = %d, actual Stat size = %d", key, sz, fi.Size())
		}
	}
	if mq.used != sum {
		t.Fatalf("used = %d, sum(sizes) = %d", mq.used, sum)
	}
}

func TestMemQuotaMultiHandleOverwriteAndRemoveRefundsExact(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := gbfs.NewMemory()
	mq := newMemQuotaFS(base, 1000)

	f1, err := mq.OpenFile(ctx, "/a", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f1.Close()
	if n, err := f1.Write(make([]byte, 600)); err != nil || n != 600 {
		t.Fatalf("f1 write 600 = (%d, %v)", n, err)
	}

	// f2 从偏移 0 覆写 100 字节：文件总大小仍是 600，不能记成 700。
	f2, err := mq.OpenFile(ctx, "/a", os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := f2.Write(make([]byte, 100)); err != nil || n != 100 {
		t.Fatalf("f2 overwrite 100 = (%d, %v)", n, err)
	}
	_ = f2.Close()
	assertMemQuotaConsistent(t, ctx, base, mq)
	mq.mu.Lock()
	used := mq.used
	mq.mu.Unlock()
	if used != 600 {
		t.Fatalf("used after overwrite = %d, want 600", used)
	}

	// 删除后必须全额释放：若误记 700 会残留，导致后续 900 字节写误拒。
	if err := mq.Remove(ctx, "/a", false); err != nil {
		t.Fatal(err)
	}
	assertMissingInSizes(t, mq, "/a")
	assertMemQuotaConsistent(t, ctx, base, mq)

	f3, err := mq.OpenFile(ctx, "/b", os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f3.Close()
	if n, err := f3.Write(make([]byte, 900)); err != nil || n != 900 {
		t.Fatalf("write 900 after Remove = (%d, %v), want no false ENOSPC", n, err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
}

func assertMissingInSizes(t *testing.T, mq *memQuotaFS, path string) {
	t.Helper()
	mq.mu.Lock()
	defer mq.mu.Unlock()
	if _, ok := mq.sizes[path]; ok {
		t.Fatalf("sizes still contains %q", path)
	}
}

func TestMemQuotaOTruncOldHandleWriteCannotBypassQuota(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := gbfs.NewMemory()
	mq := newMemQuotaFS(base, 1000)

	// 先写一个 100 字节文件并另开旧句柄（offset=0 与 offset=100 两种场景分别覆盖）。
	seed, err := mq.OpenFile(ctx, "/t", os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seed.Write(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	_ = seed.Close()
	oldHandle, err := mq.OpenFile(ctx, "/t", os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer oldHandle.Close()

	trunc, err := mq.OpenFile(ctx, "/t", os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_ = trunc.Close()
	mq.mu.Lock()
	usedAfterTrunc := mq.used
	mq.mu.Unlock()
	if usedAfterTrunc != 0 {
		t.Fatalf("used after O_TRUNC = %d, want 0", usedAfterTrunc)
	}

	// O_TRUNC 后旧句柄从 offset 0 续写 800：实际文件 800，used 必须为 800 而非 100+800 或停留在 0。
	if n, err := oldHandle.Write(make([]byte, 800)); err != nil || n != 800 {
		t.Fatalf("old handle write 800 after O_TRUNC = (%d, %v)", n, err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
	fi, err := base.Stat(ctx, "/t")
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() != 800 {
		t.Fatalf("real size after O_TRUNC + old write = %d, want 800", fi.Size())
	}

	// 同一旧句柄再写 300：文件增长到 1100 > 1000 限额，必须拒绝且不改变已入账状态。
	n, werr := oldHandle.Write(make([]byte, 300))
	if !errors.Is(werr, syscall.ENOSPC) || n != 0 {
		t.Fatalf("write exceeding limit after O_TRUNC+old-handle = (%d, %v), want ENOSPC", n, werr)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
}

func TestMemQuotaInterleavedAppendLinkRenameRemove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := gbfs.NewMemory()
	mq := newMemQuotaFS(base, 5000)

	h1, err := mq.OpenFile(ctx, "/dir/x", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer h1.Close()
	h2, err := mq.OpenFile(ctx, "/dir/x", os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer h2.Close()

	// 双句柄交错写：h1 写 100（offset 100），h2 append 50（文件 150，h2 offset 150），
	// h1 再写 80（从 h1 自身 offset 100 写到 180，不覆盖 h2 尾部之外？实际 h1 offset 仍是 100 → 末尾 180）。
	if _, err := h1.Write(make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
	if _, err := h2.Write(make([]byte, 50)); err != nil {
		t.Fatal(err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
	if _, err := h1.Write(make([]byte, 80)); err != nil {
		t.Fatal(err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)

	// 硬链按目录项计费：Link 后多一条，Remove 源路径只释放源目录项。
	if err := mq.Link(ctx, "/dir/x", "/dir/y"); err != nil {
		t.Fatal(err)
	}
	assertMemQuotaConsistent(t, ctx, base, mq)
	if err := mq.Remove(ctx, "/dir/x", false); err != nil {
		t.Fatal(err)
	}
	assertMissingInSizes(t, mq, "/dir/x")
	assertMemQuotaConsistent(t, ctx, base, mq)

	// Rename 改键不丢账。
	if err := mq.Rename(ctx, "/dir/y", "/dir/z"); err != nil {
		t.Fatal(err)
	}
	assertMissingInSizes(t, mq, "/dir/y")
	assertMemQuotaConsistent(t, ctx, base, mq)
	mq.mu.Lock()
	used, limit := mq.used, mq.limit
	mq.mu.Unlock()
	fi, err := base.Stat(ctx, "/dir/z")
	if err != nil {
		t.Fatal(err)
	}
	if used != fi.Size() || used > limit {
		t.Fatalf("after Link/Remove/Rename used=%d, real /dir/z size=%d", used, fi.Size())
	}
}

func TestMemQuotaConcurrentSameAndMultiPathRace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := gbfs.NewMemory()
	mq := newMemQuotaFS(base, 8192)

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "/shared"
			if i%3 == 0 {
				name = fmt.Sprintf("/p%d", i)
			}
			for j := 0; j < 10; j++ {
				flag := os.O_CREATE | os.O_RDWR
				if j%4 == 0 {
					flag |= os.O_APPEND
				}
				f, err := mq.OpenFile(ctx, name, flag, 0o644)
				if err != nil {
					continue
				}
				_, _ = f.Write(make([]byte, 128))
				if j%5 == 0 {
					_ = mq.Rename(ctx, name, name+".bak")
				} else if j%7 == 0 {
					_ = mq.Remove(ctx, name, false)
				}
				_ = f.Close()
			}
		}(i)
	}
	wg.Wait()
	assertMemQuotaConsistent(t, ctx, base, mq)
}
