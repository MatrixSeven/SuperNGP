package master

import (
	"encoding/json"

	"super-ngp/internal/protocol"
)

// Reserve the largest mandatory envelope (including the final newline).
// Log, upgrade and certificate commands remain queued for a later poll if
// adding them would make a valid snapshot unreadable.
func syncBytes(snapshotBytes int) int {
	return snapshotBytes + len(`{"compactHeartbeat":true,"snapshot":}`) + 1
}

func checkSyncSize(size int) error {
	if size > protocol.MaxResponseBytes {
		return problem(409, "机器同步响应需要 %d 字节，超过接入程序上限 %d 字节，请拆分服务或精简配置", size, protocol.MaxResponseBytes)
	}
	return nil
}

func fitSyncCommands(out *protocol.SyncResponse) error {
	if out.Snapshot == nil || out.Release == nil && out.CertificateJob == nil && out.LogQuery == nil && out.UpgradeAttempt == "" {
		return nil
	}
	full := *out
	full.CompactHeartbeat = true
	body, err := json.Marshal(full)
	if err != nil {
		return err
	}
	if len(body)+1 > protocol.MaxResponseBytes {
		*out = protocol.SyncResponse{Snapshot: out.Snapshot}
	}
	return nil
}

// Estimate from the reviewed payload. insertRevision checks the exact encoded
// size with the assigned revision number before changing the machine's target.
func (p *publicationPlan) checkSize(snap protocol.Snapshot, encoded int, details bool) error {
	size := syncBytes(encoded)
	if details {
		p.SyncBytes, p.SyncLimitBytes = size, protocol.MaxResponseBytes
		for _, site := range snap.Sites {
			body, err := json.Marshal(site)
			if err != nil {
				return err
			}
			if len(body) > p.LargestServiceBytes {
				p.LargestService, p.LargestServiceBytes = site.Name, len(body)
			}
		}
	}
	return checkSyncSize(size)
}
