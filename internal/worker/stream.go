package worker

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"super-ngp/internal/protocol"
)

type streamSupport struct {
	module   string
	tcp, udp bool
}

// A dynamic build flag doesn't guarantee that the matching .so was installed.
// Only trust the machine's environment and Nginx build path, never a snapshot.
func (r *Runtime) probeStream(flags []string) streamSupport {
	var support streamSupport
	if !slices.Contains(flags, "--with-stream") {
		module := os.Getenv("NGP_NGINX_STREAM_MODULE")
		if module == "" && slices.Contains(flags, "--with-stream=dynamic") {
			for _, arg := range flags {
				if path, found := strings.CutPrefix(arg, "--modules-path="); found {
					module = filepath.Join(strings.Trim(path, "'\""), "ngx_stream_module.so")
					break
				}
			}
		}
		if !filepath.IsAbs(module) {
			return support
		}
		if info, err := os.Stat(module); err != nil || !info.Mode().IsRegular() {
			return support
		}
		support.module = module
	}
	dir, err := os.MkdirTemp(r.Dir, "probe-stream-")
	if err != nil {
		return streamSupport{}
	}
	defer os.RemoveAll(dir)
	prefix := r.openRestyDefaultUser()
	if support.module != "" {
		module, err := nginxPath(support.module)
		if err != nil {
			return streamSupport{}
		}
		prefix += "load_module " + module + ";\n"
	}
	pid, err := nginxPath(filepath.Join(dir, "probe.pid"))
	if err != nil {
		return streamSupport{}
	}
	probe := func(options string) bool {
		file := filepath.Join(dir, "probe.conf")
		conf := prefix + "pid " + pid + "; error_log stderr; events {} stream { server { listen 127.0.0.1:19081" + options + "; proxy_pass 127.0.0.1:19082; } }"
		return os.WriteFile(file, []byte(conf), 0600) == nil && r.invoke(file, "-t") == nil
	}
	support.tcp = probe("")
	support.udp = runtime.GOOS != "windows" && probe(" udp reuseport")
	return support
}

func renderStreams(b *strings.Builder, streams []protocol.Stream, local localConfig, probePort int, httpPorts, dualPorts map[int]bool) error {
	if len(streams) == 0 {
		return nil
	}
	// Master previews have no target OS. Only the Worker knows which IPs
	// belong to the machine behind a wildcard listener.
	var interfaces []net.Addr
	if local.OS != "" {
		interfaces, _ = net.InterfaceAddrs()
	}
	type socket struct {
		proto string
		port  int
		ipv6  bool
	}
	seen := make(map[socket]map[netip.Addr]bool)
	ids := make(map[string]bool)
	b.WriteString("stream {\n")
	for _, stream := range streams {
		ip, err := netip.ParseAddr(stream.ListenIP)
		if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.IsMulticast() || !checkPort(stream.Port) {
			return fmt.Errorf("四层入口 %s 需要有效的监听 IP 和端口", stream.Name)
		}
		bind := local.IPv4
		if ip.Is6() {
			bind = local.ipv6()
		}
		boundIP, _ := netip.ParseAddr(bind)
		if !ip.IsLoopback() && (ip.Is6() && bind == "" || bind != "" && !boundIP.IsUnspecified() && boundIP != ip) {
			return fmt.Errorf("四层入口 %s 超出机器的绑定地址范围", stream.Name)
		}
		options := ""
		switch stream.Protocol {
		case "tcp":
			if _, used := httpPorts[stream.Port]; used && (ip.Is4() || dualPorts[stream.Port]) || stream.Port == probePort {
				return fmt.Errorf("TCP 端口 %d 已由 HTTP、HTTPS 或机器探针使用", stream.Port)
			}
		case "udp":
			if local.OS == "windows" {
				return fmt.Errorf("Windows 版 Nginx 不支持 UDP 转发")
			}
			options = " udp reuseport"
		default:
			return fmt.Errorf("四层转发协议须为 tcp 或 udp")
		}
		key := socket{stream.Protocol, stream.Port, ip.Is6()}
		anyIP := netip.IPv4Unspecified()
		if ip.Is6() {
			anyIP = netip.IPv6Unspecified()
		}
		if seen[key] == nil {
			seen[key] = make(map[netip.Addr]bool)
		}
		if seen[key][ip] || seen[key][anyIP] || ip.IsUnspecified() && len(seen[key]) != 0 {
			return fmt.Errorf("四层入口 %s 的 %s 监听地址或端口与其他入口冲突", stream.Name, stream.Protocol)
		}
		seen[key][ip] = true
		if ids[stream.ID] {
			return fmt.Errorf("四层入口 ID 重复")
		}
		if stream.Algorithm == "ip_hash" {
			return fmt.Errorf("四层入口不支持 IP 哈希算法")
		}
		ids[stream.ID] = true
		for _, server := range stream.Servers {
			if streamLoop(ip, stream.Port, server.Address, interfaces) {
				return fmt.Errorf("四层入口 %s 不可转发到自身监听地址", stream.Name)
			}
		}
		up := protocol.Upstream{ID: stream.ID, Servers: stream.Servers, Algorithm: stream.Algorithm}
		if err := renderUpstream(b, up); err != nil {
			return fmt.Errorf("四层入口 %s：%w", stream.Name, err)
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(stream.Port))
		fmt.Fprintf(b, "  server { listen %s%s; proxy_pass ngp_%s; }\n", addr, options, stream.ID)
	}
	b.WriteString("}\n")
	return nil
}

func streamLoop(listen netip.Addr, port int, backend string, interfaces []net.Addr) bool {
	host, service, err := net.SplitHostPort(backend)
	targetPort, _ := strconv.Atoi(service)
	if err != nil || targetPort != port {
		return false
	}
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return listen.IsLoopback() || listen.IsUnspecified()
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	if addr.Is4() != listen.Is4() {
		return false
	}
	if addr == listen || addr.IsUnspecified() && listen.IsLoopback() {
		return true
	}
	if !listen.IsUnspecified() {
		return false
	}
	if addr.IsLoopback() {
		return true
	}
	for _, i := range interfaces {
		if network, ok := i.(*net.IPNet); ok && network.IP.Equal(net.IP(addr.AsSlice())) {
			return true
		}
	}
	return false
}
