package master

import (
	"os/exec"
	"strings"
	"testing"
)

func TestLinuxBootstrapScriptParsesInsideHeredoc(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	for _, mode := range []string{"service", "foreground"} {
		script := makeLinuxBootstrap("https://master.example.test", "node", "fixture-token", mode)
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
