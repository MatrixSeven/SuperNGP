//go:build linux

package worker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallDebNginxRecoversOnlyWithPrivateIndexes(t *testing.T) {
	for _, scenario := range []string{"404", "missing", "third-party", "still-missing", "bad-signature"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			if err := os.Mkdir(bin, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
			t.Setenv("TEST_APT_MODE", scenario)
			t.Setenv("TEST_APT_LOG", filepath.Join(dir, "commands"))
			const apt = `#!/bin/sh
set -eu
private=
action=
pkg=
for arg do
 case "$arg" in
  Dir::State::lists=*) private=${arg#*=};;
  update|download) action=$arg;;
  nginx|nginx-core) pkg=$arg;;
 esac
done
printf '%s %s %s\n' "$action" "$pkg" "$private" >> "$TEST_APT_LOG"
case "$*" in *AllowUnauthenticated=false*AllowInsecureRepositories=false*) ;; *) exit 11;; esac
if [ "$action" = update ]; then
 test -d "$private"
 test "$private" != /var/lib/apt/lists
 case "$*" in *Dir::Cache::pkgcache=*Dir::Cache::srcpkgcache=*) ;; *) exit 12;; esac
 grep -q '^#clear APT::Update::Post-Invoke-Success;' "$private/../isolated.conf"
 echo signed > "$private/debian"
 if [ "$TEST_APT_MODE" = third-party ]; then echo 'E: unrelated source is not signed'; exit 100; fi
 exit 0
fi
if [ -z "$private" ] || [ "$TEST_APT_MODE" = still-missing ]; then
 case "$TEST_APT_MODE" in
 missing) echo 'E: Unable to locate package nginx';;
 bad-signature) echo 'E: The following packages cannot be authenticated!';;
 *) echo 'E: Failed to fetch package: 404  Not Found';;
 esac
 exit 100
fi
test -f "$private/debian"
touch nginx_1_fixture.deb
`
			const dpkg = `#!/bin/sh
set -eu
test "$1" = "-x"
test -f "$2"
mkdir -p "$3/usr/sbin"
printf '#!/bin/sh\necho nginx version: nginx/1.0\n' > "$3/usr/sbin/nginx"
chmod 700 "$3/usr/sbin/nginx"
`
			for name, script := range map[string]string{"apt-get": apt, "dpkg-deb": dpkg} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			dest := filepath.Join(dir, "runtime", "nginx")
			err := installDebNginx(context.Background(), dest, nil)
			b, e := os.ReadFile(os.Getenv("TEST_APT_LOG"))
			if e != nil {
				t.Fatal(e)
			}
			n := strings.Count(string(b), "update ")
			if scenario == "bad-signature" {
				if err == nil || n != 0 {
					t.Fatalf("unexpected auth retry: %v\n%s", err, b)
				}
				return
			}
			if n != 1 || strings.Count(string(b), "download ") != 2 {
				t.Fatalf("wrong retry sequence: %s", b)
			}
			if scenario == "still-missing" {
				if err == nil {
					t.Fatal("accepted unavailable package")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(dest); err != nil {
				t.Fatal(err)
			}
		})
	}
}
