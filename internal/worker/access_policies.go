package worker

import (
	"fmt"
	"strings"

	"super-ngp/internal/protocol"
)

func NormalizeAccessPolicy(policy protocol.AccessPolicy) (protocol.AccessPolicy, error) {
	policy.Name = strings.TrimSpace(policy.Name)
	if policy.Name == "" || len(policy.Name) > 128 {
		return policy, fmt.Errorf("策略组名称须为 1–128 字节")
	}
	if policy.Mode != "allow_only" && policy.Mode != "deny_only" {
		return policy, fmt.Errorf("请选择白名单或黑名单")
	}
	if len(policy.Entries) > 1024 || (policy.Mode == "allow_only" && len(policy.Entries) == 0) {
		return policy, fmt.Errorf("白名单至少需要一条规则，策略组最多 1024 条")
	}
	entries := make([]protocol.AccessEntry, 0, len(policy.Entries))
	seen := make(map[string]bool)
	for _, entry := range policy.Entries {
		entry, err := NormalizeAccessEntry(entry)
		if err != nil {
			return policy, err
		}
		if seen[entry.CIDR] {
			return policy, fmt.Errorf("重复的 IP 或 CIDR：%s", entry.CIDR)
		}
		seen[entry.CIDR] = true
		entries = append(entries, entry)
	}
	policy.Entries = entries
	return policy, nil
}

func NormalizeAccessEntry(entry protocol.AccessEntry) (protocol.AccessEntry, error) {
	addresses, err := ipNetworks([]string{entry.CIDR}, 1, false)
	if err != nil {
		return entry, err
	}
	entry.CIDR, entry.Note = addresses[0], strings.TrimSpace(entry.Note)
	if len(entry.Note) > 512 {
		return entry, fmt.Errorf("%s 的备注最多 512 字节", entry.CIDR)
	}
	return entry, nil
}

func policyAccess(group protocol.AccessPolicy) *protocol.IPAccess {
	if group.ID == "" {
		return nil
	}
	mode := "deny"
	if group.Mode == "allow_only" {
		mode = "allow"
	}
	addresses := make([]string, 0, len(group.Entries))
	for _, entry := range group.Entries {
		addresses = append(addresses, entry.CIDR)
	}
	return &protocol.IPAccess{Mode: mode, Addresses: addresses}
}

func writeAccessRules(b *strings.Builder, policy *protocol.IPAccess, indent string) {
	if policy == nil {
		return
	}
	fallback := "allow"
	if policy.Mode == "allow" {
		fallback = "deny"
	}
	for _, address := range policy.Addresses {
		fmt.Fprintf(b, "%s%s %s;\n", indent, policy.Mode, address)
	}
	fmt.Fprintf(b, "%s%s all;\n", indent, fallback)
}

func snapshotAccess(groups []protocol.AccessPolicy) (map[string]*protocol.IPAccess, error) {
	result := make(map[string]*protocol.IPAccess, len(groups))
	for _, group := range groups {
		if !identifier.MatchString(group.ID) || result[group.ID] != nil {
			return nil, fmt.Errorf("无效或重复的访问控制策略 ID")
		}
		normalized, err := NormalizeAccessPolicy(group)
		if err != nil {
			return nil, err
		}
		result[group.ID] = policyAccess(normalized)
	}
	return result, nil
}
