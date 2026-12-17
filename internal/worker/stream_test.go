package worker

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"super-ngp/internal/protocol"
)

func TestStreamLoop(t *testing.T) {
	interfaces := []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.5")}, &net.IPNet{IP: net.ParseIP("2001:db8::5")}}
	for _, tc := range []struct {
		listen, backend string
		loop            bool
	}{
		{"127.0.0.1", "localhost:9876", true},
		{"::1", "LOCALHOST.:9876", true},
		{"0.0.0.0", "192.0.2.5:9876", true},
		{"::", "[2001:db8::5]:9876", true},
		{"0.0.0.0", "192.0.2.7:9876", false},
		{"0.0.0.0", "192.0.2.5:9877", false},
		{"0.0.0.0", "[::1]:9876", false},
		{"192.0.2.5", "localhost:9876", false},
	} {
		if streamLoop(netip.MustParseAddr(tc.listen), 9876, tc.backend, interfaces) != tc.loop {
			t.Errorf("loop check: %+v", tc)
		}
	}
}

func TestStreamRendering(t *testing.T) {
	stream := protocol.Stream{ID: "test", Protocol: "tcp", ListenIP: "127.0.0.1", Port: 1234, Servers: []protocol.UpstreamServer{{Address: "[::1]:6666"}}}
	snap := protocol.Snapshot{Revision: 1, Streams: []protocol.Stream{stream}}
	local := localConfig{OS: "linux", streamModule: "/opt/a b/ngx_stream_module.so"}
	rendered := func(s protocol.Snapshot) (string, error) {
		return render(s, "/test", 1235, "test", true, local)
	}
	conf, err := rendered(snap)
	if err != nil || !strings.HasPrefix(conf, "load_module \"/opt/a b/ngx_stream_module.so\";") || !strings.Contains(conf, "\n}\nstream {") || !strings.Contains(conf, "listen 127.0.0.1:1234; proxy_pass ngp_test;") {
		t.Fatalf("render stream: %s %v", conf, err)
	}
	if conf, err = rendered(protocol.Snapshot{Revision: 1}); err != nil || strings.Contains(conf, "load_module") || strings.Contains(conf, "\nstream {") {
		t.Fatal("HTTP-only config requires stream", err)
	}
	other := stream
	other.ID = "second"
	for _, mutate := range []func(*protocol.Stream){
		func(s *protocol.Stream) { s.ListenIP = "0.0.0.0" },
		func(s *protocol.Stream) { s.ListenIP = "127.0.0.1;" },
		func(s *protocol.Stream) { s.Protocol = "udp;" },
		func(s *protocol.Stream) { s.Port = 1235 },
		func(s *protocol.Stream) { s.Port = 0 },
		func(s *protocol.Stream) { s.Port = 65536 },
		func(s *protocol.Stream) { s.Port = 4567; s.Algorithm = "ip_hash" },
		func(s *protocol.Stream) {
			s.Port = 4567
			s.Servers = []protocol.UpstreamServer{{Address: "localhost:4567"}}
		},
		func(s *protocol.Stream) {
			s.Port = 4567
			s.Servers = []protocol.UpstreamServer{{Address: "foo;bar:22"}}
		},
	} {
		item := other
		mutate(&item)
		if _, err = rendered(protocol.Snapshot{Revision: 1, Streams: []protocol.Stream{stream, item}}); err == nil {
			t.Errorf("accepted invalid stream %+v", item)
		}
	}
	other.Protocol = "udp"
	snap.Streams = append(snap.Streams, other)
	if _, err = rendered(snap); err != nil {
		t.Fatal(err)
	}
	local.OS = "windows"
	if _, err = rendered(snap); err == nil {
		t.Error("Windows accepted UDP")
	}
	local.OS = "linux"
	snap.Sites = []protocol.Site{{ID: "http", Domains: []string{"a.test"}, Enabled: true, HTTPPort: 1234}}
	if _, err = rendered(snap); err == nil {
		t.Error("stream overlaps HTTP")
	}
	snap.Streams = snap.Streams[1:]
	if _, err = rendered(snap); err != nil {
		t.Fatal("UDP should not conflict with HTTP", err)
	}
}

func TestRealStreamTCPUDP(t *testing.T) {
	r, _ := testRuntime(t)
	if !slices.Contains(r.capabilities(), protocol.StreamTCP) || !slices.Contains(r.capabilities(), protocol.StreamUDP) {
		if os.Getenv("NGP_NGINX_STREAM_MODULE") != "" {
			t.Fatal("Nginx failed to load the specified stream module")
		}
		t.Skip("test Nginx lacks TCP or UDP support")
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	go func() {
		c, err := tcp.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(4 * time.Second))
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err == nil {
			fmt.Fprintf(c, "tcp:%s", b)
		}
	}()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		b := make([]byte, 20)
		if n, addr, err := udp.ReadFrom(b); err == nil {
			udp.WriteTo(append([]byte("udp:"), b[:n]...), addr)
		}
	}()
	port := testPort(t)
	snap := protocol.Snapshot{Revision: 1}
	if err = r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	// A graceful quit would retain the test datagram session until the
	// Nginx UDP timeout. Stop only this fixture's private master.
	t.Cleanup(func() {
		if _, ok := r.actual(); ok {
			if err := r.invoke("entry.conf", "-s", "stop"); err != nil {
				t.Error(err)
			}
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				if _, ok = r.actual(); !ok {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	})
	snap.Revision++
	for proto, addr := range map[string]net.Addr{"tcp": tcp.Addr(), "udp": udp.LocalAddr()} {
		snap.Streams = append(snap.Streams, protocol.Stream{ID: proto, Protocol: proto, ListenIP: "127.0.0.1", Port: port, Servers: []protocol.UpstreamServer{{Address: addr.String()}}})
	}
	if err = r.Apply(snap); err != nil {
		t.Fatal(err)
	}
	for _, proto := range []string{"tcp", "udp"} {
		c, err := net.DialTimeout(proto, fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err = c.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 8)
		_, err = io.ReadFull(c, buf)
		c.Close()
		if err != nil || string(buf) != proto+":ping" {
			t.Fatalf("%s transfer: %s %v", proto, buf, err)
		}
	}
	if err = r.Apply(protocol.Snapshot{Revision: 3}); err != nil {
		t.Fatal(err)
	}
	conf, err := os.ReadFile(filepath.Join(r.Dir, "revisions", r.state.Current, "nginx.conf"))
	if err != nil || strings.Contains(string(conf), "load_module") || strings.Contains(string(conf), "\nstream {") {
		t.Fatal("stream still active", err)
	}
}
