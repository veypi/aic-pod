package host

import (
	"github.com/veypi/aic-pod/core/protocol"
	"os"
	"reflect"
	"runtime"
	"testing"
)

func TestDropRuntimeEnv(t *testing.T) {
	in := []string{"PATH=/usr/bin", "HOME=/root", "GOMEMLIMIT=1GiB", "GODEBUG=gctrace=1", "godebug=lowercase"}
	out := dropRuntimeEnv(in)
	want := []string{"PATH=/usr/bin", "HOME=/root"}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("dropRuntimeEnv=%q, want %q", out, want)
	}
}

func TestHostEnvironmentPaths(t *testing.T) {
	path, home := "/usr/bin:/bin", "/home/agent"
	if runtime.GOOS == "windows" {
		path, home = `C:\Windows\System32;C:\Tools`, `C:\Users\agent`
	}
	env := map[string]string{
		"PATH": NormalizeHostPathList(path), "HOME": protocol.NormalizeHostPath(home),
		"EMPTY": "", "DEMO": "value with spaces=a:b", "TMPDIR": "/tmp",
	}
	tmp := "/tmp"
	if runtime.GOOS == "windows" {
		tmp = os.TempDir()
	}
	want := []string{"DEMO=value with spaces=a:b", "EMPTY=", "HOME=" + home, "PATH=" + path, "TMPDIR=" + tmp}
	wantMap := map[string]string{"DEMO": "value with spaces=a:b", "EMPTY": "", "HOME": home, "PATH": path, "TMPDIR": tmp}
	if got := HostEnvMapToOS(env); !reflect.DeepEqual(got, wantMap) {
		t.Fatalf("service environment=%q, want %q", got, wantMap)
	}
	if got := HostEnvToOS(env); !reflect.DeepEqual(got, want) {
		t.Fatalf("environment=%q, want %q", got, want)
	}
	if env["TMPDIR"] != "/tmp" {
		t.Fatal("conversion mutated invocation")
	}
	seed := HostEnvFromOS([]string{"PATH=" + path, "HOME=" + home, "EMPTY=", "DEMO=value with spaces=a:b"})
	delete(env, "TMPDIR")
	if !reflect.DeepEqual(seed, env) {
		t.Fatalf("shell environment=%q, want %q", seed, env)
	}
}
