package master

import (
	"encoding/json"
	"strconv"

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

// The review token must not change just because another machine published a
// revision. Use the predicted sequence number for the estimate only. Insertion
// checks the actual encoded bytes again before updating the machine's target.
func (p *publicationPlan) checkSize(db queryer, snap protocol.Snapshot, encoded int, summary bool) error {
	size := syncBytes(encoded)
	if p.Action != "sync" {
		var next int64
		if err := db.QueryRow("SELECT coalesce((SELECT seq FROM sqlite_sequence WHERE name='revisions'),0)+1").Scan(&next); err != nil {
			return err
		}
		size += len(strconv.FormatInt(next, 10)) - len(strconv.FormatInt(snap.Revision, 10))
	}
	if !summary {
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
