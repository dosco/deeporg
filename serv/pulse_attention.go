package serv

import (
	"cmp"
	"slices"
	"time"
)

const pulseUrgentWindow = 30 * time.Minute

type pulseAttention struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Why       string         `json:"why"`
	Urgent    bool           `json:"urgent"`
	Expires   *time.Time     `json:"expires_at,omitempty"`
	Deadline  *time.Time     `json:"deadline,omitempty"`
	Requested *time.Time     `json:"requested_at,omitempty"`
	Trigger   *approvalCount `json:"trigger,omitempty"`
	Measure   *pulseMeasure  `json:"measure,omitempty"`
	Effect    string         `json:"effect,omitempty"`
}

// The candidate contains only typed facts from current, authorized records.
// A deadline must come from the work itself. Approval expiry has its own field.
type pulseCandidate struct {
	pulseAttention
	measured    bool
	version     string
	since       time.Time
	shared      bool
	containment bool
}

func rankPulse(now time.Time, candidates []pulseCandidate) ([]pulseCandidate, time.Time, bool) {
	var next time.Time
	var conflict bool
	byID := make(map[string]pulseCandidate, len(candidates))
	conflicts := make(map[string]bool)
	for _, item := range candidates {
		item.Urgent = item.containment || item.Deadline != nil && !item.Deadline.After(now.Add(pulseUrgentWindow))
		if conflicts[item.ID] {
			continue
		}
		if prior, ok := byID[item.ID]; ok {
			// A receipt claim can change the allowed decision without
			// changing the proposal hash. Never prefer the first read.
			if prior.version != item.version || prior.Kind != item.Kind || prior.Why != item.Why ||
				prior.containment != item.containment || prior.shared != item.shared ||
				!prior.since.Equal(item.since) || !samePulseTime(prior.Expires, item.Expires) || !samePulseTime(prior.Deadline, item.Deadline) {
				delete(byID, item.ID)
				conflicts[item.ID] = true
				conflict = true
			}
			continue
		}
		byID[item.ID] = item
	}
	ranked := make([]pulseCandidate, 0, len(byID))
	for _, item := range byID {
		if item.Expires != nil && !now.Before(*item.Expires) {
			continue
		}
		ranked = append(ranked, item)
		if item.Expires != nil {
			next = pulseBoundary(now, next, *item.Expires, item.Expires.Add(-pulseUrgentWindow))
		}
		if item.Deadline != nil {
			next = pulseBoundary(now, next, item.Deadline.Add(-pulseUrgentWindow))
		}
	}
	slices.SortFunc(ranked, func(a, b pulseCandidate) int {
		if a.Urgent != b.Urgent {
			if a.Urgent {
				return -1
			}
			return 1
		}
		if a.containment != b.containment {
			if a.containment {
				return -1
			}
			return 1
		}
		ak, at := pulseTimeOrder(now, a)
		bk, bt := pulseTimeOrder(now, b)
		if order := cmp.Or(cmp.Compare(ak, bk), at.Compare(bt)); order != 0 {
			return order
		}
		if a.shared != b.shared {
			if a.shared {
				return 1
			}
			return -1
		}
		if a.since.IsZero() != b.since.IsZero() {
			if a.since.IsZero() {
				return 1
			}
			return -1
		}
		return cmp.Or(a.since.Compare(b.since), cmp.Compare(a.ID, b.ID))
	})
	return ranked, next, conflict
}

func samePulseTime(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

func pulseTimeOrder(now time.Time, item pulseCandidate) (int, time.Time) {
	if item.Deadline != nil {
		return 0, *item.Deadline
	}
	if item.Expires != nil && !item.Expires.After(now.Add(pulseUrgentWindow)) {
		return 1, *item.Expires
	}
	return 2, time.Time{}
}

func pulseBoundary(now, next time.Time, times ...time.Time) time.Time {
	for _, at := range times {
		if at.After(now) && (next.IsZero() || at.Before(next)) {
			next = at
		}
	}
	return next
}
