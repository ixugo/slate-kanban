package mcpapi

import "time"

// Result fields survive MCP transports that hide HTTP response headers.
type leaseInfo struct {
	Remaining *int64 `json:"lease_remaining_seconds,omitempty"`
	RenewSoon bool   `json:"renew_soon,omitempty"`
}

func leaseAt(expires *time.Time) leaseInfo {
	if expires == nil {
		return leaseInfo{}
	}
	left := time.Until(*expires)
	seconds := max(int64(0), int64(left/time.Second))
	return leaseInfo{Remaining: &seconds, RenewSoon: left > 0 && left <= 5*time.Minute}
}

func addLease(out map[string]any, expires *time.Time) {
	info := leaseAt(expires)
	if info.Remaining != nil {
		out["claim_expires_at"] = expires
		out["lease_remaining_seconds"] = *info.Remaining
		out["renew_soon"] = info.RenewSoon
	}
}
