package mokusync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// macOS's firewall allows or blocks apps rather than ports.
const socketfilterfw = "/usr/libexec/ApplicationFirewall/socketfilterfw"

func (e *Engine) checkFirewall(ctx context.Context, port int) FirewallStatus {
	state, err := exec.CommandContext(ctx, socketfilterfw, "--getglobalstate").Output()
	if err != nil || !strings.Contains(string(state), "State = 1") && !strings.Contains(string(state), "State = 2") {
		return FirewallStatus{}
	}
	exe, err := os.Executable()
	if err != nil {
		return FirewallStatus{}
	}
	out, err := exec.CommandContext(ctx, socketfilterfw, "--getappblocked", exe).Output()
	if err == nil && strings.Contains(string(out), "permitted") {
		return FirewallStatus{}
	}
	return FirewallStatus{Blocked: true, CanAllow: true}
}

func (e *Engine) allowFirewall(ctx context.Context, port int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// The path goes in as an argument so AppleScript quotes it for the shell.
	script := []string{
		"on run argv",
		"set p to quoted form of item 1 of argv",
		fmt.Sprintf(`do shell script "%[1]s --add " & p & " && %[1]s --unblockapp " & p with administrator privileges`, socketfilterfw),
		"end run",
	}
	args := []string{}
	for _, line := range script {
		args = append(args, "-e", line)
	}
	out, err := exec.CommandContext(ctx, "osascript", append(args, exe)...).CombinedOutput()
	if err != nil && strings.Contains(string(out), "-128") {
		return ErrFirewallCancelled
	}
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}
