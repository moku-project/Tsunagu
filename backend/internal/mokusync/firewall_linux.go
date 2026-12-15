package mokusync

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// nixosOpenPorts lists the ports the programs.moku NixOS module opened.
const nixosOpenPorts = "/etc/moku/sync-firewall"

// ufw's rules aren't readable without root, so a successful Allow is remembered instead.
const keyUfwAllowed = "sync_firewall_ufw_port"

func (e *Engine) checkFirewall(ctx context.Context, port int) FirewallStatus {
	canAllow := hasCommand("pkexec") && (os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != "")
	switch {
	case fileExists("/etc/NIXOS"):
		if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "firewall.service").Run() != nil {
			return FirewallStatus{}
		}
		return FirewallStatus{Blocked: !nixosOpens(port), NixOS: true}
	case hasCommand("firewall-cmd") && exec.CommandContext(ctx, "firewall-cmd", "--state").Run() == nil:
		if exec.CommandContext(ctx, "firewall-cmd", "--query-port", fmt.Sprintf("%d/tcp", port)).Run() == nil {
			return FirewallStatus{}
		}
		return FirewallStatus{Blocked: true, CanAllow: canAllow}
	case ufwEnabled():
		var v string
		_ = e.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, keyUfwAllowed).Scan(&v)
		if v == strconv.Itoa(port) {
			return FirewallStatus{}
		}
		return FirewallStatus{Blocked: true, CanAllow: canAllow && hasCommand("ufw")}
	}
	return FirewallStatus{}
}

func (e *Engine) allowFirewall(ctx context.Context, port int) error {
	var script string
	ufw := false
	switch {
	case fileExists("/etc/NIXOS"):
		return errors.New("on NixOS, set programs.moku.openFirewall = true in the system configuration")
	case hasCommand("firewall-cmd") && exec.CommandContext(ctx, "firewall-cmd", "--state").Run() == nil:
		ports := fmt.Sprintf("--add-port=%d/tcp --add-port=%d/udp", port, mdnsPort)
		script = "firewall-cmd " + ports + " && firewall-cmd --permanent " + ports
	case ufwEnabled() && hasCommand("ufw"):
		script = fmt.Sprintf("ufw allow %d/tcp && ufw allow %d/udp", port, mdnsPort)
		ufw = true
	default:
		return errors.New("no supported firewall tool found")
	}
	// One pkexec for both commands, so the password is asked once.
	out, err := exec.CommandContext(ctx, "pkexec", "sh", "-c", script).CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
		return ErrFirewallCancelled
	}
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	if ufw {
		_, err = e.db.ExecContext(ctx, `INSERT INTO app_settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = CURRENT_TIMESTAMP`, keyUfwAllowed, strconv.Itoa(port))
	}
	return err
}

func nixosOpens(port int) bool {
	f, err := os.Open(nixosOpenPorts)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == strconv.Itoa(port) {
			return true
		}
	}
	return false
}

func ufwEnabled() bool {
	b, err := os.ReadFile("/etc/ufw/ufw.conf")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "ENABLED=yes") {
			return true
		}
	}
	return false
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
