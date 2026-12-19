package execution

import (
	"testing"
)

func TestDeferredLogsAppearOnlyAfterExecutionSettles(t *testing.T) {
	tasks := NewTaskTableWithCaps(1, 1)
	run := tasks.register(func() {}, "long running", TaskMeta{
		Owner: "u1", Session: "s1", RequestID: "deferred-log-test",
		LogOut: "/u/u1/.exec/out.log", LogErr: "/u/u1/.exec/err.log", DeferLogs: true,
	})
	if _, err := tasks.adoptBackground(run); err != nil {
		t.Fatal(err)
	}
	run.mu.Lock()
	running := snapshotLocked(run)
	run.mu.Unlock()
	if running.LogOut != "" || running.LogErr != "" {
		t.Fatalf("running task exposed unpublished logs: %+v", running)
	}
	tasks.finish(run, &ExecResult{ExitCode: 0}, nil)
	run.mu.Lock()
	finished := snapshotLocked(run)
	run.mu.Unlock()
	if finished.LogOut != "/u/u1/.exec/out.log" || finished.LogErr != "/u/u1/.exec/err.log" {
		t.Fatalf("finished task must expose published logs: %+v", finished)
	}
}
