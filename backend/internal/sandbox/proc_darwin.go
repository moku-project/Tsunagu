//go:build darwin

package sandbox

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func childSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func afterStart(*exec.Cmd) error { return nil }

func processAlive(cmd *exec.Cmd) bool {
	return cmd.Process.Signal(syscall.Signal(0)) == nil
}

// isSandboxProcess reports whether pid is a sandbox JVM, by its command line.
func isSandboxProcess(pid int) bool {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	return err == nil && strings.Contains(string(out), sandboxMainClass)
}
