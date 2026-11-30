package indexer

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/veypi/vsh/commands"
)

// TestCandidatesConcurrentWithWatcherUpdates 锁定一个真实并发缺陷：
// Candidates 持读锁遍历整张表，而 watcher 事件的 apply() 要写锁。
// Go 的 RWMutex 写者优先：写者一旦排队，后续读者全被挡住 → 查询挂死。
func TestCandidatesConcurrentWithWatcherUpdates(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 40; i++ {
		writeIndexFile(t, filepath.Join(root, "f"+strconv.Itoa(i)+".txt"), "alpha content here\n")
	}
	s, err := New(Config{Roots: []string{root}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	canonical := canonicalRootPath(t, root)
	waitCandidates(t, s, commands.FileIndexQuery{Root: canonical, FilesOnly: true}, func(paths []string) bool {
		return len(paths) >= 40
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup
	// 查询方：持续查询。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"alpha"}})
		}
	}()
	// 变更方：持续改文件，触发 watcher 事件 → apply() 要写锁。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			name := filepath.Join(root, "mutating.txt")
			os.WriteFile(name, []byte("alpha "+time.Now().String()+"\n"), 0o644)
			time.Sleep(2 * time.Millisecond)
		}
	}()

	// 查询必须在 20 秒内持续有进展：写者排队时读者不该被饿死。
	deadline := time.Now().Add(20 * time.Second)
	progress := make(chan struct{}, 1)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			s.Candidates(context.Background(), commands.FileIndexQuery{Root: canonical, Literals: []string{"alpha"}})
			select {
			case progress <- struct{}{}:
			default:
			}
		}
	}()
	count := 0
	for time.Now().Before(deadline) {
		select {
		case <-progress:
			count++
			if count > 100 {
				close(stop)
				wg.Wait()
				return
			}
		case <-time.After(5 * time.Second):
			close(stop)
			wg.Wait()
			t.Fatalf("candidates stalled: only %d queries completed in 20s (writer starvation)", count)
		}
	}
	close(stop)
	wg.Wait()
}
