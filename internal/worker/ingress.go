package worker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"super-ngp/internal/protocol"
)

// Local ingress files are provisioned by the operator on the target. A
// snapshot can select a profile but cannot upload or refer to arbitrary files.
func ingressProfile(ref string) (string, string, error) {
	bundle, name, _ := strings.Cut(ref, "/")
	if !identifier.MatchString(bundle) || !identifier.MatchString(name) {
		return "", "", errors.New("local ingress must use a bundle/profile name")
	}
	return bundle, name, nil
}

func (local localConfig) ingressFile(bundle, name string) (string, error) {
	if local.OS != "" && local.OS != "linux" {
		return "", errors.New("local ingress profiles require Linux")
	}
	root := local.IngressDir
	if root == "" {
		root = "/managed/ingress"
	}
	return nginxPath(filepath.Join(root, bundle, name+".conf"))
}

func renderIngressBundles(b *strings.Builder, sites []protocol.Site, local localConfig) error {
	seen := make(map[string]bool)
	for _, site := range sites {
		if !site.Enabled || site.LocalIngress == "" {
			continue
		}
		bundle, _, err := ingressProfile(site.LocalIngress)
		if err != nil {
			return err
		}
		if seen[bundle] {
			continue
		}
		seen[bundle] = true
		path, err := local.ingressFile(bundle, "http")
		if err != nil {
			return err
		}
		fmt.Fprintf(b, "  include %s;\n", path)
	}
	return nil
}
