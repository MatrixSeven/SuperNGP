package master

import (
	"database/sql"
	"slices"

	"super-ngp/internal/protocol"
)

const releaseVersionLimit = 2

// Releases are read in publication order. A platform uploaded later belongs
// to the original version group and does not change that group's age.
func recentReleaseVersions(releases []protocol.Release) []string {
	seen := make(map[string]bool)
	var versions []string
	for _, release := range releases {
		version := normalizeVersion(release.Version)
		if !seen[version] {
			seen[version] = true
			versions = append(versions, version)
		}
	}
	return versions[max(0, len(versions)-releaseVersionLimit):]
}

func releaseCatalog(releases []protocol.Release) []protocol.Release {
	versions := recentReleaseVersions(releases)
	out := make([]protocol.Release, 0)
	for _, version := range slices.Backward(versions) {
		for _, release := range releases {
			if normalizeVersion(release.Version) == version {
				out = append(out, release)
			}
		}
	}
	return out
}

func retireStaleReleases(tx *sql.Tx, releases []protocol.Release) ([]string, error) {
	recent := recentReleaseVersions(releases)
	var removed []string
	var nodes []Node
	for _, release := range releases {
		if slices.Contains(recent, normalizeVersion(release.Version)) {
			continue
		}
		if nodes == nil {
			var err error
			nodes, err = list[Node](tx, "node")
			if err != nil {
				return nil, err
			}
		}
		if releaseInUse(nodes, release) != nil {
			continue
		}
		if err := queueReleaseRemoval(tx, nodes, release.ID); err != nil {
			return nil, err
		}
		removed = append(removed, release.ID)
	}
	return removed, nil
}

func (s *Server) retireOldReleases() error {
	return transaction(s.db, func(tx *sql.Tx) error {
		releases, err := list[protocol.Release](tx, "release")
		if err != nil {
			return err
		}
		_, err = retireStaleReleases(tx, releases)
		return err
	})
}
