package embedded

import (
	"context"
	"net"
	"net/http"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"

	sandboxv1 "tsunagu/backend/internal/sandbox/gen/sandbox/v1"
)

type host struct {
	sandboxv1.UnimplementedExtensionServiceServer
}

func (host) ListLoadedExtensions(context.Context, *sandboxv1.Empty) (*sandboxv1.ExtensionList, error) {
	return &sandboxv1.ExtensionList{}, nil
}

func TestStartRequiresToken(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(g, host{})
	go g.Serve(lis)
	defer g.Stop()

	if err := Start(t.TempDir(), lis.Addr().String(), "host-token"); err != nil {
		t.Fatal(err)
	}
	defer Stop()
	if err := Start(t.TempDir(), lis.Addr().String(), "x"); err == nil {
		t.Fatal("second Start succeeded")
	}

	query := func(token string) int {
		req, _ := http.NewRequest(http.MethodPost, BaseURL()+"/api/graphql", strings.NewReader(`{"query":"{ __typename }"}`))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := query(""); code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", code)
	}
	if code := query(APIToken()); code != http.StatusOK {
		t.Fatalf("with token: %d", code)
	}
	if LocalSourceDir() == "" {
		t.Fatal("LocalSourceDir empty while running")
	}

	if err := Stop(); err != nil {
		t.Fatal(err)
	}
	if BaseURL() != "" || LocalSourceDir() != "" {
		t.Fatal("BaseURL or LocalSourceDir set after Stop")
	}
}

func TestStartDeferredThenAttach(t *testing.T) {
	if err := AttachSandbox("127.0.0.1:1", "x"); err == nil {
		t.Fatal("AttachSandbox succeeded while stopped")
	}
	if err := Start(t.TempDir(), "", ""); err != nil {
		t.Fatal(err)
	}
	defer Stop()

	req, _ := http.NewRequest(http.MethodPost, BaseURL()+"/api/graphql", strings.NewReader(`{"query":"{ __typename }"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+APIToken())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("API before attach: %d", resp.StatusCode)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	sandboxv1.RegisterExtensionServiceServer(g, host{})
	go g.Serve(lis)
	defer g.Stop()
	if err := AttachSandbox(lis.Addr().String(), "host-token"); err != nil {
		t.Fatal(err)
	}

	// A host that is not listening is reported at attach time.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := dead.Addr().String()
	dead.Close()
	if err := AttachSandbox(deadAddr, "host-token"); err == nil {
		t.Fatal("AttachSandbox succeeded with no host listening")
	}
}

func TestMemorySettings(t *testing.T) {
	defer SetCacheSizesMB(0, 0)
	defer SetMemoryLimitMB(0)
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(-1))

	SetCacheSizesMB(0, 0)
	if mangaCacheMB != defaultMangaCacheMB || streamCacheMB != defaultStreamCacheMB {
		t.Fatalf("defaults = %d/%d", mangaCacheMB, streamCacheMB)
	}
	SetCacheSizesMB(16, 8)
	if mangaCacheMB != 16 || streamCacheMB != 8 {
		t.Fatalf("sizes = %d/%d, want 16/8", mangaCacheMB, streamCacheMB)
	}

	if os.Getenv("GOMEMLIMIT") == "" {
		SetMemoryLimitMB(200)
		mu.Lock()
		applyMemoryLimit()
		mu.Unlock()
		if got := debug.SetMemoryLimit(-1); got != 200<<20 {
			t.Fatalf("memory limit = %d, want %d", got, 200<<20)
		}
	}
	TrimMemory() // must not panic while stopped
}

// The Android app stops and starts the server in-process. Background tasks
// started with context.Background() outlived each Stop and piled up.
func TestRestartDoesNotLeakGoroutines(t *testing.T) {
	dir := t.TempDir()
	cycle := func() {
		if err := Start(dir, "", ""); err != nil {
			t.Fatal(err)
		}
		if err := Stop(); err != nil {
			t.Fatal(err)
		}
	}
	cycle() // warm up process-wide workers and pools
	time.Sleep(200 * time.Millisecond)
	before := runtime.NumGoroutine()
	for i := 0; i < 3; i++ {
		cycle()
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+3 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+3 {
		buf := make([]byte, 1<<20)
		t.Fatalf("goroutines grew from %d to %d over 3 restarts:\n%s", before, after, buf[:runtime.Stack(buf, true)])
	}
}
