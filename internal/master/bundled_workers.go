package master

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"super-ngp/internal/protocol"
)

// VERSION opts a release directory into automatic registration. A plain
// development build still serves its local Worker directly on enrollment.
func (s *Server) importBundledWorkers() error {
	dir := s.opts.ArtifactsDir
	data, err := os.ReadFile(filepath.Join(dir, "VERSION"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	version := "v" + normalizeVersion(string(data))
	if !versionPattern.MatchString(version) || !semver.IsValid(version) {
		return fmt.Errorf("invalid bundled Worker version: %q", version)
	}
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	checksums := map[string]string{}
	for line := range strings.SplitSeq(string(sums), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			checksums[fields[1]] = fields[0]
		}
	}
	releases, err := list[protocol.Release](s.db, "release")
	if err != nil {
		return err
	}
	// Container images carry only their native architecture. Full binary
	// releases include both. Never silently ignore a missing native artifact.
	for _, arch := range []string{"amd64", "arm64"} {
		name := workerArtifactName("linux", arch)
		if checksums[name] == "" && arch != runtime.GOARCH {
			continue
		}
		// Do not copy on restart or let a rolled-back Master replace newer Workers.
		if slices.ContainsFunc(releases, func(r protocol.Release) bool {
			return r.OS == "linux" && r.Arch == arch && semver.Compare("v"+normalizeVersion(r.Version), version) >= 0
		}) {
			continue
		}
		if checksums[name] == "" {
			return fmt.Errorf("missing SHA256SUMS entry for %s", name)
		}
		file, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		_, err = s.storeRelease(file, protocol.Release{OS: "linux", Arch: arch, Version: version, SHA256: checksums[name]})
		file.Close()
		if err != nil {
			return fmt.Errorf("register %s: %w", name, err)
		}
	}
	return nil
}
