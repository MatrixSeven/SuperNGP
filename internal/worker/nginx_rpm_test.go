//go:build linux

package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRPMFamilyDetection(t *testing.T) {
	for _, c := range []struct {
		release string
		rpm     bool
	}{
		{"ID=rocky\nVERSION_ID=\"9.7\"\n", true},
		{"ID=\"centos\"\nID_LIKE=\"rhel fedora\"\n", true},
		{"ID=almalinux\n", true},
		{"ID=custom\nID_LIKE='rhel fedora'\n", true},
		{"ID=debian\nVERSION_ID=13\n", false},
		{"ID=ubuntu\nID_LIKE=debian\n", false},
		{"ID=arch\nID_LIKE=fedoratest\n", false},
	} {
		if got := parseLinuxRelease([]byte(c.release)).rpmBased(); got != c.rpm {
			t.Errorf("is RPM-based for %q = %v, want %v", c.release, got, c.rpm)
		}
	}
}

func TestRPMNginxInstallUsesNativePackage(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "dnf.args")
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("NGP_TEST_RPM_ARGS", argsFile)
	t.Setenv("NGP_TEST_RPM_BIN", dir)
	for file, script := range map[string]string{
		"sudo": "#!/bin/sh\n[ \"$1\" = -n ] && [ \"$2\" = -- ] || exit 5\nshift 2\nexec \"$@\"\n",
		"dnf":  "#!/bin/sh\nset -eu\nprintf '%s\\n' \"$@\" > \"$NGP_TEST_RPM_ARGS\"\nprintf '#!/bin/sh\\nexit 0\\n' > \"$NGP_TEST_RPM_BIN/nginx\"\nchmod +x \"$NGP_TEST_RPM_BIN/nginx\"\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	path, err := installRPMNginx(context.Background(), linuxRelease{id: "rocky", version: "9"}, nil)
	if err != nil || path != filepath.Join(dir, "nginx") {
		t.Fatalf("installed nginx %q: %v", path, err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil || string(args) != "-y\n--setopt=gpgcheck=1\n--setopt=*.gpgcheck=1\ninstall\nnginx\n" {
		t.Fatalf("package manager args = %q, %v", args, err)
	}
	reused, err := selectNginx(context.Background(), LocalOptions{DataDir: t.TempDir()})
	if err != nil || !strings.HasPrefix(reused, dir+"/") {
		t.Fatalf("did not reuse installed nginx: %q %v", reused, err)
	}
}
