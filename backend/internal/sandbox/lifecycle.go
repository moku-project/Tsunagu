package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type logWriter struct{ prefix string }

func (w *logWriter) Write(p []byte) (int, error) {
	log.Print(w.prefix + string(p))
	return len(p), nil
}

// defaultReadyTimeout bounds how long a starting sandbox may take to answer.
// A JVM loading many extensions on a slow disk can take well over half a
// minute, and killing it then only starts the same slow boot over.
const defaultReadyTimeout = 3 * time.Minute

// sandboxMainClass is the JVM entry point, which also identifies a sandbox
// process by its command line.
const sandboxMainClass = "tsunagu.MainKt"

type SupervisedClient struct {
	jarPath           string
	port              int
	extDir            string
	storageDir        string
	novelEnabled      bool
	addr              string
	token             string
	external          bool
	idleTimeout       time.Duration
	heapMB            int
	flaresolverrURLFn func() string

	// buildCmd makes the sandbox command listening on port; tests replace it.
	buildCmd     func(port int) (*exec.Cmd, error)
	readyTimeout time.Duration

	// life is the sandbox's own lifetime. A start runs on it, not on the
	// context of whichever request happened to trigger it, so a request that
	// gives up doesn't abandon (and later kill) a JVM that is still booting.
	life     context.Context
	stopLife context.CancelFunc

	mu         sync.Mutex
	cmd        *exec.Cmd
	exited     chan struct{} // closed once cmd has been reaped
	stopping   *atomic.Bool  // set when the server itself stops cmd, so its exit isn't reported as a failure
	client     *Client
	adopted    bool // client talks to a sandbox this process did not spawn
	lastAccess time.Time
	holds      int    // long jobs that reuse one *Client; the reaper waits for them
	boot       *start // the start in progress, shared by every caller waiting on it

	stopReaper chan struct{}
}

// start is one attempt to bring the sandbox up; done closes when it ends.
type start struct {
	done   chan struct{}
	client *Client
	err    error
}

type SupervisedConfig struct {
	JarPath       string
	Port          int
	ExtensionsDir string
	StorageDir    string
	NovelEnabled  bool
	Addr          string
	// Token is sent with every call; an embedder's host checks it.
	Token string
	// External means the embedder runs the sandbox at Addr; it is never spawned.
	External            bool
	IdleTimeout         time.Duration
	HeapMB              int
	FlareSolverrURLFunc func() string
}

func NewSupervised(cfg SupervisedConfig) *SupervisedClient {
	life, stopLife := context.WithCancel(context.Background())
	sc := &SupervisedClient{
		jarPath:           cfg.JarPath,
		port:              cfg.Port,
		extDir:            cfg.ExtensionsDir,
		storageDir:        cfg.StorageDir,
		novelEnabled:      cfg.NovelEnabled,
		addr:              cfg.Addr,
		token:             cfg.Token,
		external:          cfg.External,
		idleTimeout:       cfg.IdleTimeout,
		heapMB:            cfg.HeapMB,
		flaresolverrURLFn: cfg.FlareSolverrURLFunc,
		readyTimeout:      defaultReadyTimeout,
		life:              life,
		stopLife:          stopLife,
		stopReaper:        make(chan struct{}),
	}
	sc.buildCmd = sc.jvmCommand
	go sc.reapLoop()
	return sc
}

// Ensure returns a client for a running sandbox, starting one if needed. The
// start itself carries on in the background if ctx ends first; the next call
// joins it instead of starting over.
func (sc *SupervisedClient) Ensure(ctx context.Context) (*Client, error) {
	sc.mu.Lock()
	sc.lastAccess = time.Now()
	if sc.client != nil && (sc.processAlive() || sc.adopted && sc.client.usable()) {
		c := sc.client
		sc.mu.Unlock()
		return c, nil
	}
	b := sc.boot
	if b == nil {
		if sc.life.Err() != nil {
			sc.mu.Unlock()
			return nil, errors.New("sandbox is shut down")
		}
		if sc.external && sc.addr == "" {
			sc.mu.Unlock()
			return nil, ErrHostNotAttached
		}
		if sc.client != nil {
			sc.client.Close()
			sc.client = nil
		}
		sc.adopted = false
		b = &start{done: make(chan struct{})}
		sc.boot = b
		go sc.runStart(b)
	}
	sc.mu.Unlock()

	select {
	case <-b.done:
		return b.client, b.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (sc *SupervisedClient) runStart(b *start) {
	client, adopted, err := sc.bringUp()
	sc.mu.Lock()
	if sc.boot == b {
		sc.boot = nil
		if err == nil {
			sc.client = client
			sc.adopted = adopted
			clearPageLists()
		}
	} else if client != nil {
		// Attach or Shutdown replaced this start while it ran.
		client.Close()
		client, err = nil, errors.New("sandbox start was superseded")
	}
	sc.mu.Unlock()
	b.client, b.err = client, err
	close(b.done)
}

// bringUp connects to the external host, adopts a sandbox already listening at
// the configured address, or spawns one, and waits until it answers.
func (sc *SupervisedClient) bringUp() (*Client, bool, error) {
	ctx, cancel := context.WithTimeout(sc.life, sc.readyTimeout)
	defer cancel()

	sc.mu.Lock()
	external, addr, token := sc.external, sc.addr, sc.token
	sc.mu.Unlock()

	if external {
		c, err := waitReady(ctx, addr, token, nil)
		if err != nil {
			return nil, false, fmt.Errorf("extension host at %s: %w", addr, err)
		}
		log.Printf("sandbox: ready at %s", addr)
		return c, true, nil
	}

	sc.mu.Lock()
	if sc.cmd != nil && !sc.processAlive() {
		log.Printf("sandbox: process exited unexpectedly, respawning")
		sc.killLocked()
	}
	spawned := sc.cmd != nil
	sc.mu.Unlock()

	if !spawned {
		if c, err := NewClient(addr, token); err == nil {
			checkCtx, cancelCheck := context.WithTimeout(ctx, 2*time.Second)
			_, pingErr := c.ListLoadedExtensions(checkCtx)
			cancelCheck()
			if pingErr == nil {
				log.Printf("sandbox: adopting existing process at %s", addr)
				return c, true, nil
			}
			c.Close()
		}
		sc.mu.Lock()
		err := sc.spawnLocked()
		sc.mu.Unlock()
		if err != nil {
			return nil, false, err
		}
	}

	// A process that is still alive (and booting) is waited on, never killed
	// and respawned: that would only restart the same slow boot.
	sc.mu.Lock()
	cmd, exited, addr := sc.cmd, sc.exited, sc.addr
	sc.mu.Unlock()
	c, err := waitReady(ctx, addr, token, exited)
	if err == nil {
		log.Printf("sandbox: ready at %s", addr)
		return c, false, nil
	}
	sc.mu.Lock()
	if sc.cmd == cmd && cmd != nil && sc.life.Err() == nil {
		// Only a sandbox that never answered within readyTimeout, or that
		// died, is cleaned up here.
		sc.killLocked()
	}
	sc.mu.Unlock()
	return nil, false, err
}

// errExited means the sandbox process died before it answered.
var errExited = errors.New("sandbox process exited during startup")

// waitReady polls addr until the sandbox answers, ctx ends, or exited closes.
func waitReady(ctx context.Context, addr, token string, exited <-chan struct{}) (*Client, error) {
	backoff := 200 * time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return nil, readyErr(err)
		}
		client, err := NewClient(addr, token)
		if err == nil {
			checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, pingErr := client.ListLoadedExtensions(checkCtx)
			cancel()
			if pingErr == nil {
				return client, nil
			}
			client.Close()
		}
		select {
		case <-ctx.Done():
			return nil, readyErr(ctx.Err())
		case <-exited: // nil for an external host: never fires
			return nil, errExited
		case <-time.After(backoff):
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

func readyErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("sandbox did not become ready within timeout")
	}
	return err
}

func (sc *SupervisedClient) processAlive() bool {
	if sc.cmd == nil || sc.cmd.Process == nil {
		return false
	}
	select {
	case <-sc.exited:
		return false
	default:
	}
	return processAlive(sc.cmd)
}

func (sc *SupervisedClient) pidFile() string {
	return filepath.Join(sc.storageDir, "sandbox.pid")
}

func (sc *SupervisedClient) killStalePid() {
	b, err := os.ReadFile(sc.pidFile())
	if err != nil {
		return
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return
	}
	// The pid may have been reused by an unrelated program since the file was
	// written; only a process that is a sandbox JVM is killed.
	if isSandboxProcess(pid) {
		if p, err := os.FindProcess(pid); err == nil {
			log.Printf("sandbox: killing leftover sandbox process %d", pid)
			_ = p.Kill()
		}
	}
	_ = os.Remove(sc.pidFile())
}

// portFree reports whether nothing listens on the loopback port.
func portFree(port int) bool {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// pickPortLocked returns the configured port when it is free, or else any free
// loopback port, and points addr at it. Something else holding the configured
// port (it didn't answer as a sandbox when adoption was tried) used to make
// every start fail its wait and respawn forever.
func (sc *SupervisedClient) pickPortLocked() int {
	port := sc.port
	if port <= 0 || !portFree(port) {
		if p, err := freePort(); err == nil {
			if port > 0 {
				log.Printf("sandbox: port %d is taken by another program; using %d", port, p)
			}
			port = p
		}
	}
	host := "localhost"
	if h, _, err := net.SplitHostPort(sc.addr); err == nil && h != "" {
		host = h
	}
	sc.addr = net.JoinHostPort(host, strconv.Itoa(port))
	return port
}

func (sc *SupervisedClient) jvmCommand(port int) (*exec.Cmd, error) {
	resolved, err := resolveRuntime(sc.jarPath)
	if err != nil {
		return nil, fmt.Errorf("resolving sandbox runtime: %w", err)
	}
	log.Printf("sandbox: spawning %s -cp %s tsunagu.MainKt (source: %s)",
		resolved.JavaBin, resolved.JarPath, resolved.Source)
	heap := sc.heapMB
	if heap <= 0 {
		heap = 1024
	}
	cmd := exec.Command(resolved.JavaBin,
		"-Dpolyglot.engine.WarnInterpreterOnly=false",
		"-Djava.net.preferIPv4Stack=true",
		fmt.Sprintf("-Xmx%dm", heap),
		"-XX:+UseSerialGC",
		// Give freed heap back to the system: a small floor (the default is 1/64 of RAM), shrinking to
		// what is live in one go rather than in steps, after the full collection the sandbox runs when it
		// goes idle (IdleHeapTrimmer).
		fmt.Sprintf("-Xms%dm", min(32, heap)),
		"-XX:MinHeapFreeRatio=10",
		"-XX:MaxHeapFreeRatio=30",
		"-XX:-ShrinkHeapInSteps",
		"-XX:TieredStopAtLevel=1",
		"-XX:+ExitOnOutOfMemoryError",
		"-XX:+HeapDumpOnOutOfMemoryError",
		"-XX:HeapDumpPath="+filepath.Join(sc.storageDir, "sandbox-oom.hprof"),
		// A crash report goes beside the heap dump rather than into whatever directory the server runs in.
		"-XX:ErrorFile="+filepath.Join(sc.storageDir, "sandbox-crash-%p.log"),
		// Java's regex recurses per repetition (unlike Android's ICU), so large-page scrapers overflow small stacks.
		// Stacks are reserved, not committed, so this costs memory only when deep calls touch it.
		"-Xss64m",
		"-cp", resolved.JarPath,
		sandboxMainClass,
	)
	cmd.Env = append(os.Environ(),
		"SANDBOX_PORT="+strconv.Itoa(port),
		"SANDBOX_EXTENSIONS_DIR="+sc.extDir,
		"SANDBOX_STORAGE_DIR="+sc.storageDir,
		"SANDBOX_ENABLE_NOVEL="+strconv.FormatBool(sc.novelEnabled),
	)
	if sc.flaresolverrURLFn != nil {
		if u := sc.flaresolverrURLFn(); u != "" {
			cmd.Env = append(cmd.Env, "SANDBOX_FLARESOLVERR_URL="+u)
		}
	}
	if tmp := usableSandboxTempDir(); tmp != "" {
		cmd.Env = append(cmd.Env, "TMP="+tmp, "TEMP="+tmp)
		log.Printf("sandbox: redirecting child TMP/TEMP to %s (default temp dir rejects AF_UNIX sockets)", tmp)
	}
	return cmd, nil
}

// outOfMemoryExitCode is the status the JVM exits with under -XX:+ExitOnOutOfMemoryError.
const outOfMemoryExitCode = 3

// describeExit says why a sandbox the server didn't stop exited, in terms a user can act on. Until it
// did, the log only said the process "exited unexpectedly", which left a kill by the system's
// out-of-memory killer, a crash and an extension stuck in a loop looking the same.
func describeExit(state *os.ProcessState, heapMB int, storageDir string) string {
	if heapMB <= 0 {
		heapMB = 1024
	}
	ws, _ := state.Sys().(syscall.WaitStatus)
	switch {
	case state.ExitCode() == runawayExitCode:
		return "stopped itself because an extension kept using CPU after its request was abandoned " +
			"(the [sandbox] lines above name it); a fresh sandbox starts on the next request"
	case state.ExitCode() == outOfMemoryExitCode:
		return fmt.Sprintf("ran out of memory with its %d MB heap; raise sandbox_heap_mb if this happens often "+
			"(a heap dump is in %s)", heapMB, filepath.Join(storageDir, "sandbox-oom.hprof"))
	case ws.Signaled() && ws.Signal() == syscall.SIGKILL:
		return "was killed by the system (SIGKILL) while running; on Linux that is usually the kernel's " +
			"out-of-memory killer, which `journalctl -k | grep -i oom` (or `dmesg`) confirms"
	case ws.Signaled():
		return fmt.Sprintf("crashed (%v); the JVM's crash report is in %s", ws.Signal(),
			filepath.Join(storageDir, "sandbox-crash-<pid>.log"))
	default:
		return fmt.Sprintf("exited unexpectedly (%v)", state)
	}
}

// runawayExitCode is the status the sandbox exits with when an extension won't stop using CPU (RUNAWAY_EXIT_CODE in
// sandbox/src/main/kotlin/tsunagu/Main.kt).
const runawayExitCode = 75

func (sc *SupervisedClient) spawnLocked() error {
	sc.killStalePid()
	cmd, err := sc.buildCmd(sc.pickPortLocked())
	if err != nil {
		return err
	}
	cmd.SysProcAttr = childSysProcAttr()
	cmd.Stdout = &logWriter{prefix: "[sandbox] "}
	cmd.Stderr = &logWriter{prefix: "[sandbox] "}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawning sandbox process: %w", err)
	}
	if err := afterStart(cmd); err != nil {
		log.Printf("sandbox: afterStart: %v", err)
	}
	_ = os.MkdirAll(sc.storageDir, 0o755)
	_ = os.WriteFile(sc.pidFile(), []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)
	// Reap immediately: an unreaped child stays a zombie, which still answers
	// signal 0 and would make processAlive report a crashed sandbox as healthy.
	exited := make(chan struct{})
	stopping := new(atomic.Bool)
	heap := sc.heapMB
	go func() {
		_ = cmd.Wait()
		if !stopping.Load() && cmd.ProcessState != nil {
			log.Printf("sandbox: %s", describeExit(cmd.ProcessState, heap, sc.storageDir))
		}
		close(exited)
	}()
	sc.cmd = cmd
	sc.exited = exited
	sc.stopping = stopping
	return nil
}

func (sc *SupervisedClient) reapLoop() {
	interval := 1 * time.Minute
	if sc.idleTimeout > 0 {
		interval = sc.idleTimeout / 4
		if interval < 5*time.Second {
			interval = 5 * time.Second
		}
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			sc.maybeReap()
		case <-sc.stopReaper:
			return
		}
	}
}

func (sc *SupervisedClient) maybeReap() {
	if sc.idleTimeout <= 0 {
		return
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.cmd == nil || sc.client == nil || sc.holds > 0 {
		return
	}
	if time.Since(sc.lastAccess) < sc.idleTimeout {
		return
	}
	log.Printf("sandbox: idle for %s, reaping process", sc.idleTimeout)
	sc.killLocked()
}

func (sc *SupervisedClient) killLocked() {
	if sc.client != nil {
		sc.client.Close()
		sc.client = nil
	}
	if sc.cmd != nil && sc.cmd.Process != nil {
		sc.stopping.Store(true)
		_ = sc.cmd.Process.Kill()
		<-sc.exited
	}
	sc.cmd = nil
	sc.exited = nil
	_ = os.Remove(sc.pidFile())
}

// Hold keeps the sandbox from being reaped as idle until release is called.
func (sc *SupervisedClient) Hold() (release func()) {
	sc.mu.Lock()
	sc.holds++
	sc.lastAccess = time.Now()
	sc.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			sc.mu.Lock()
			sc.holds--
			sc.lastAccess = time.Now()
			sc.mu.Unlock()
		})
	}
}

// SetSpawnOptions changes settings the sandbox only reads at startup; call Restart to apply them.
func (sc *SupervisedClient) SetSpawnOptions(novelEnabled bool, heapMB int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.novelEnabled = novelEnabled
	sc.heapMB = heapMB
}

// Restart kills the running process so the next Ensure respawns it with fresh env vars.
func (sc *SupervisedClient) Restart() {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.cmd == nil {
		return
	}
	log.Printf("sandbox: restarting to pick up new config")
	sc.killLocked()
}

// ErrHostNotAttached is returned while an external sandbox has no address yet.
var ErrHostNotAttached = errors.New("extension host not attached yet")

// Attach points an external sandbox at the embedder's host, which may start later or move ports.
func (sc *SupervisedClient) Attach(addr, token string) error {
	if !sc.external {
		return errors.New("sandbox is not external")
	}
	if addr == "" {
		return errors.New("extension host address is required")
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.client != nil {
		sc.client.Close()
		sc.client = nil
	}
	sc.adopted = false
	sc.boot = nil // a start against the old address no longer counts
	sc.addr, sc.token = addr, token
	return nil
}

func (sc *SupervisedClient) Shutdown() {
	close(sc.stopReaper)
	sc.stopLife() // ends a start in progress
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.killLocked()
}
