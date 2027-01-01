package serv

import "time"

// The grant is the only path to this particular operation. A successful
// release requires the durable use claim. Positive claims do not prove
// that the browser displayed data, or that an approval was executed.
func permissionUsage(p permission, state string, now time.Time, days int) (string, string) {
	window := time.Duration(days) * 24 * time.Hour
	start := now.Add(-window).Unix()
	if state != "active" {
		return "partial", "ended"
	}
	coverage := "complete"
	if p.Starts > start {
		coverage = "partial"
	}
	switch {
	case p.LastUsed >= start:
		return coverage, "claimed"
	case coverage == "complete":
		return coverage, "unused"
	default:
		return coverage, "insufficient"
	}
}
