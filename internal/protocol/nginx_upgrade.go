package protocol

const NginxUpgradeCapability = "nginx-upgrade"

// Nginx packages use the same signature as Worker packages but distinct,
// content-addressed IDs. A rollback selects the local predecessor only.
type NginxUpgrade struct {
	Attempt   string   `json:"attempt"`
	ReleaseID string   `json:"releaseId,omitempty"`
	Version   string   `json:"version"`
	Status    string   `json:"status"`
	Error     string   `json:"error,omitempty"`
	Rollback  bool     `json:"rollback,omitempty"`
	Release   *Release `json:"release,omitempty"`
}

func (u *NginxUpgrade) Active() bool {
	return u != nil && (u.Status == "pending" || u.Status == UpgradeDownloading || u.Status == "switching")
}
