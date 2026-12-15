package mokusync

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

const createNoWindow = 0x08000000

// The installer adds a rule under the same name.
const firewallRuleName = "Moku Sync"

// errorCancelled is ERROR_CANCELLED, what the script exits with when the UAC prompt is dismissed.
const errorCancelled = 1223

func hidden(cmd *exec.Cmd, cmdline string) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow, CmdLine: cmdline}
	return cmd
}

func (e *Engine) checkFirewall(ctx context.Context, port int) FirewallStatus {
	netsh := hidden(exec.CommandContext(ctx, "netsh"), fmt.Sprintf(`netsh advfirewall firewall show rule name="%s"`, firewallRuleName))
	if netsh.Run() == nil {
		return FirewallStatus{}
	}
	out, err := powershell(ctx, "(Get-NetFirewallProfile | Where-Object Enabled).Count").Output()
	if err == nil && strings.TrimSpace(string(out)) == "0" {
		return FirewallStatus{}
	}
	return FirewallStatus{Blocked: true, CanAllow: true}
}

func (e *Engine) allowFirewall(ctx context.Context, port int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	// Only devices on the same network, whatever Windows calls it: home networks are often marked Public.
	add := fmt.Sprintf(`netsh advfirewall firewall add rule name="%s" dir=in action=allow program="%s" enable=yes profile=any remoteip=localsubnet`,
		firewallRuleName, exe)
	cmdline := fmt.Sprintf(`/c netsh advfirewall firewall delete rule name="%s" & %s protocol=TCP localport=%d && %s protocol=UDP localport=%d`,
		firewallRuleName, add, port, add, mdnsPort)
	script := fmt.Sprintf(`try { $p = Start-Process cmd.exe -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ArgumentList '%s'; exit $p.ExitCode } catch { exit %d }`,
		strings.ReplaceAll(cmdline, "'", "''"), errorCancelled)
	err = powershell(ctx, script).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == errorCancelled {
		return ErrFirewallCancelled
	}
	return err
}

// An encoded command skips a second layer of quoting.
func powershell(ctx context.Context, script string) *exec.Cmd {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[2*i:], u)
	}
	return hidden(exec.CommandContext(ctx, "powershell"),
		"powershell -NoProfile -NonInteractive -EncodedCommand "+base64.StdEncoding.EncodeToString(b))
}
