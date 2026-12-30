package sandbox

import (
	"context"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

type fakeSandbox struct {
	sandboxv1.UnimplementedExtensionServiceServer
}

func (fakeSandbox) ListLoadedExtensions(context.Context, *sandboxv1.Empty) (*sandboxv1.ExtensionList, error) {
	return &sandboxv1.ExtensionList{}, nil
}

// TestHelperSandbox fakes the JVM: waits FAKE_SANDBOX_DELAY, serves on SANDBOX_PORT; FAKE_SANDBOX_EXIT dies at once.
func TestHelperSandbox(t *testing.T) {
	if os.Getenv("FAKE_SANDBOX") != "1" {
		t.Skip("helper process")
	}
	if os.Getenv("FAKE_SANDBOX_EXIT") == "1" {
		os.Exit(3)
	}
	d, _ := time.ParseDuration(os.Getenv("FAKE_SANDBOX_DELAY"))
	time.Sleep(d)
	lis, err := net.Listen("tcp", "127.0.0.1:"+os.Getenv("SANDBOX_PORT"))
	if err != nil {
		os.Exit(4)
	}
	srv := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(srv, fakeSandbox{})
	_ = srv.Serve(lis)
	os.Exit(0)
}

type spawnLog struct {
	mu    sync.Mutex
	ports []int
}

func (l *spawnLog) get() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]int(nil), l.ports...)
}

func newFakeSupervised(t *testing.T, port int, env ...string) (*SupervisedClient, *spawnLog) {
	t.Helper()
	sc := NewSupervised(SupervisedConfig{
		Port:       port,
		Addr:       net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		StorageDir: t.TempDir(),
	})
	spawns := &spawnLog{}
	sc.buildCmd = func(p int) (*exec.Cmd, error) {
		spawns.mu.Lock()
		spawns.ports = append(spawns.ports, p)
		spawns.mu.Unlock()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperSandbox$")
		cmd.Env = append(os.Environ(), append([]string{"FAKE_SANDBOX=1", "SANDBOX_PORT=" + strconv.Itoa(p)}, env...)...)
		return cmd, nil
	}
	t.Cleanup(sc.Shutdown)
	return sc, spawns
}

func unusedPort(t *testing.T) int {
	t.Helper()
	p, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A request giving up mid-boot must not get the booting JVM killed and restarted.
func TestEnsureWaitsForSlowBootAcrossRequests(t *testing.T) {
	sc, spawns := newFakeSupervised(t, unusedPort(t), "FAKE_SANDBOX_DELAY=1500ms")

	short, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := sc.Ensure(short); err == nil {
		t.Fatal("expected the impatient request to time out")
	}

	ctx, cancel2 := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel2()
	if _, err := sc.Ensure(ctx); err != nil {
		t.Fatalf("second Ensure: %v", err)
	}
	if n := len(spawns.get()); n != 1 {
		t.Fatalf("the booting sandbox was killed and respawned (%d spawns)", n)
	}
}

// A JVM dying at startup is noticed at once, not after the 30 s wait.
func TestEnsureNoticesExitDuringStartup(t *testing.T) {
	sc, _ := newFakeSupervised(t, unusedPort(t), "FAKE_SANDBOX_EXIT=1")
	start := time.Now()
	_, err := sc.Ensure(context.Background())
	if err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("took %s to notice the sandbox died", time.Since(start))
	}
}

// A held configured port must not respawn on the same port forever.
func TestEnsureUsesAnotherPortWhenTaken(t *testing.T) {
	squatter, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer squatter.Close()
	taken := squatter.Addr().(*net.TCPAddr).Port

	sc, spawns := newFakeSupervised(t, taken)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := sc.Ensure(ctx); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if ports := spawns.get(); len(ports) != 1 || ports[0] == taken {
		t.Fatalf("spawned on ports %v, want one spawn off port %d", ports, taken)
	}
}

// A stale pid file naming a reused pid must not kill an unrelated program.
func TestKillStalePidSparesUnrelatedProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no sleep binary")
	}
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Skipf("sleep unavailable: %v", err)
	}
	exited := make(chan struct{})
	go func() { _ = other.Wait(); close(exited) }()
	defer func() { _ = other.Process.Kill(); <-exited }()

	sc := &SupervisedClient{storageDir: t.TempDir()}
	if err := os.WriteFile(sc.pidFile(), []byte(strconv.Itoa(other.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	sc.killStalePid()

	select {
	case <-exited:
		t.Fatal("an unrelated process named by a stale pid file was killed")
	case <-time.After(300 * time.Millisecond):
	}
	if _, err := os.Stat(sc.pidFile()); !os.IsNotExist(err) {
		t.Fatalf("stale pid file kept (stat err %v)", err)
	}
}

// A sandbox killed by the system (OOM killer SIGKILL) is reported as such.
func TestDescribeExit(t *testing.T) {
	run := func(script string) *os.ProcessState {
		cmd := exec.Command("sh", "-c", script)
		_ = cmd.Run()
		return cmd.ProcessState
	}
	for script, want := range map[string]string{
		"kill -9 $$":  "killed by the system",
		"exit 3":      "ran out of memory with its 512 MB heap",
		"exit 75":     "kept using CPU",
		"kill -11 $$": "crashed (segmentation fault)",
		"exit 1":      "exited unexpectedly (exit status 1)",
	} {
		if got := describeExit(run(script), 512, "/data"); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want it to mention %q", script, got, want)
		}
	}
}
