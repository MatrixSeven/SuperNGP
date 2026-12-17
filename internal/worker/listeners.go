package worker

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"super-ngp/internal/protocol"
)

// RuntimeLimits resolves the defaults used by previously enrolled Workers.
func RuntimeLimits(p protocol.LogPolicy, targetOS string) (string, int, error) {
	processes := p.WorkerProcesses
	switch processes {
	case "":
		processes = "1"
	case "auto":
	default:
		n, err := strconv.Atoi(processes)
		if err != nil || n < 1 || n > 256 || strconv.Itoa(n) != processes {
			return "", 0, errors.New("worker_processes must be auto or an integer from 1 to 256")
		}
	}
	if targetOS == "windows" {
		processes = "1"
	}
	connections := p.WorkerConnections
	if connections == 0 {
		connections = 1024
	}
	if connections < 64 || connections > 65535 {
		return "", 0, errors.New("worker_connections must be from 64 to 65535")
	}
	return processes, connections, nil
}

type localConfig struct {
	liveRules                                      bool
	streamModule                                   string
	IPv4, IPv6, LogsDir, OS, IngressDir, NginxUser string
}

var nginxUsername = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)

func (local localConfig) validateNginxUser() error {
	if local.NginxUser == "" {
		return nil
	}
	if local.OS != "linux" {
		return errors.New("--nginx-user is supported only on Linux")
	}
	if !nginxUsername.MatchString(local.NginxUser) {
		return errors.New("--nginx-user requires a Linux account name of up to 32 characters")
	}
	if os.Geteuid() != 0 {
		return errors.New("--nginx-user requires running the Worker as root")
	}
	return nil
}

func (local localConfig) ipv6() string {
	if local.IPv6 != "" {
		return local.IPv6
	}
	ip := net.ParseIP(local.IPv4)
	switch {
	case local.IPv4 == "" || ip.IsUnspecified():
		return "::"
	case ip.IsLoopback():
		return "::1"
	default:
		// A registration bound to a specific interface must explicitly select its IPv6 address.
		return ""
	}
}

func (local localConfig) validate() error {
	if local.IPv4 != "" {
		ip, err := netip.ParseAddr(local.IPv4)
		if err != nil || !ip.Is4() {
			return errors.New("invalid IPv4 listener address")
		}
	}
	if local.IPv6 != "" {
		ip, err := netip.ParseAddr(local.IPv6)
		if err != nil || !ip.Is6() || ip.Is4In6() || ip.Zone() != "" || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
			return errors.New("--bind-ipv6 requires a local IPv6 address without a zone")
		}
	}
	return local.validateNginxUser()
}

func (local localConfig) checkIPv6() error {
	ip := local.ipv6()
	if ip == "" {
		return errors.New("a Worker with an interface-specific --bind-ip needs --bind-ipv6 for dual-stack sites")
	}
	ln, err := net.Listen("tcp6", net.JoinHostPort(ip, "0"))
	if err != nil {
		return fmt.Errorf("IPv6 listener %s: %w", ip, err)
	}
	return ln.Close()
}

func (local localConfig) listeners(port int, v4, v6 bool, options string) string {
	var b strings.Builder
	write := func(addr string) {
		fmt.Fprintf(&b, "listen %s%s; ", addr, options)
	}
	p := strconv.Itoa(port)
	if v4 {
		if local.IPv4 == "" {
			write(p)
		} else {
			write(net.JoinHostPort(local.IPv4, p))
		}
	}
	if v6 {
		write(net.JoinHostPort(local.ipv6(), p))
	}
	return b.String()
}

func (local localConfig) logFile(name string) (string, error) {
	if local.LogsDir == "" {
		return "logs/" + name, nil
	}
	if !filepath.IsAbs(local.LogsDir) {
		return "", errors.New("log directory must be absolute")
	}
	return nginxPath(filepath.Join(local.LogsDir, name))
}
