package worker

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// nginx -t cannot exercise init_by_lua or handle a request. Run one process
// with private Unix sockets before signalling the existing master.
func (r *Runtime) probeOpenResty() error {
	dir, err := os.MkdirTemp("", "ngp-or-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	test := *r
	test.Dir = dir
	rev := filepath.Join(dir, "revisions", "probe")
	for _, p := range []string{rev, filepath.Join(dir, "logs")} {
		if err = os.MkdirAll(p, 0700); err != nil {
			return err
		}
	}
	sock := filepath.Join(dir, "request.sock")
	listen, err := nginxPath("unix:" + sock)
	if err != nil {
		return err
	}
	conf := "daemon off; master_process off; pid probe.pid; error_log stderr; events {}\nhttp {\n  access_log off;\n  server { listen " + listen + ";\n    set $ngp_site 'test';\n    return 204;\n  }\n}\n"
	if err = os.WriteFile(filepath.Join(rev, "guard.conf"), []byte(conf), 0600); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(rev, "rules.bin"), []byte(`{"Revision":1,"Sites":{"test":{}},"Sets":{},"ACME":{},"Exempt":{}}`+"\n"), 0600); err != nil {
		return err
	}
	path, err := test.runtimeConfig("probe")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := nginxCmd(exec.CommandContext(ctx, test.Binary, test.args(path)...))
	cmd.Dir = dir
	var output bytes.Buffer
	cmd.Stderr = &output
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	client := guardClient(sock)
	for {
		resp, e := client.Get("http://localhost/")
		if e == nil {
			resp.Body.Close()
			if resp.StatusCode != 204 {
				return fmt.Errorf("Lua 探测返回 %d", resp.StatusCode)
			}
			break
		}
		if ctx.Err() != nil {
			_ = cmd.Wait()
			return fmt.Errorf("隔离实例未就绪 %s %.400s", e, output.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	data := `{"Revision":2,"Sites":{"test":{"Blocks":[{"field":"path","match":"equals","value":"/"}]}},"Sets":{},"ACME":{},"Exempt":{}}` + "\n"
	if err = test.postGuard("/rules", bytes.NewBufferString(data)); err != nil {
		return err
	}
	resp, err := client.Get("http://localhost/")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		return fmt.Errorf("动态规则未生效，返回 %d", resp.StatusCode)
	}
	return nil
}

func guardClient(socket string) *http.Client {
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	return &http.Client{Transport: tr, Timeout: 2 * time.Second, CheckRedirect: noRedirect}
}
