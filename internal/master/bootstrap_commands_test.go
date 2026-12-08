package master

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestAuthenticatedOneLineBootstrapDoesNotConsumeToken(t *testing.T) {
	f := newFixture(t)
	node, token := f.node("install target")
	const scriptURL = "/api/bootstrap/linux.sh?mode=service"
	f.call("GET", scriptURL, nil, 401, "", nil)
	quick := makeLinuxQuickCommand("https://master.example.test", token, "service")
	if !strings.Contains(quick, "Authorization: Bearer "+token) ||
		!strings.Contains(quick, "https://master.example.test"+scriptURL+"'") {
		t.Fatal("invalid authenticated script launcher")
	}
	for range 2 {
		body := f.call("GET", scriptURL, nil, 200, token, nil)
		if !bytes.Contains(body, []byte(node)) || !bytes.Contains(body, []byte("install target")) {
			t.Fatal("script missing its authorized machine identity")
		}
	}
	f.call("POST", "/api/worker/join", joinInput(token), 200, "", nil)
	f.call("GET", scriptURL, nil, 401, token, nil)
}

func TestLinuxBootstrapScriptParsesInsideHeredoc(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	for _, mode := range []string{"service", "foreground"} {
		script := makeLinuxBootstrap("https://master.example.test", "node", "test machine", "fixture-token", mode)
		_, body, ok := strings.Cut(script, "\n")
		if !ok {
			t.Fatal("bootstrap is missing its heredoc body")
		}
		for _, input := range []string{script, strings.TrimSuffix(body, "SUPER_NGP_BOOTSTRAP\n")} {
			cmd := exec.Command(bash, "-n")
			cmd.Stdin = strings.NewReader(input)
			if result, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s bootstrap syntax: %v: %s", mode, err, result)
			}
		}
	}
}
