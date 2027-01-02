package serv

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

// Seven local calendar dates ending today. Each series describes currently
// visible records by their latest close/finish time, never reconstructed
// queue history. Nil means unavailable, distinct from seven observed zeros.
const pulseDays = 7

var errPulseDay = errors.New("day outside Pulse activity window")

type pulseActivity struct {
	Days      [pulseDays]string `json:"days"`
	Verified  []int64           `json:"verified,omitempty"`
	Unchecked []int64           `json:"unchecked,omitempty"`
	Completed []int64           `json:"completed,omitempty"`
	Failed    []int64           `json:"failed,omitempty"`
}

func pulseActivityStart(now time.Time, loc *time.Location) time.Time {
	local := now.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1-pulseDays)
}

func pulseDayEnd(day, now time.Time) time.Time {
	end := day.AddDate(0, 0, 1).Add(-time.Nanosecond)
	if now.Before(end) {
		return now
	}
	return end
}

// A day selected in Explore can only narrow the activity window. The default
// list still uses the configured reporting week and includes outstanding work.
func (s *graphjinService) pulseListWindow(ctx context.Context, list *pulseExplore, now time.Time) (time.Time, error) {
	window, err := s.pulseWindow(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	list.From, list.Zone = &window.From, window.Zone
	if list.Day == "" {
		return now, nil
	}
	loc := window.From.Location()
	start, err := time.ParseInLocation(time.DateOnly, list.Day, loc)
	if err != nil || start.Before(pulseActivityStart(now, loc)) || start.After(now) {
		return time.Time{}, errPulseDay
	}
	list.From = &start
	return pulseDayEnd(start, now), nil
}

func (s *graphjinService) pulseActivityList(ctx context.Context, ns, owner string, list *pulseExplore, now time.Time) (bool, error) {
	window, err := s.pulseWindow(ctx, now)
	if err != nil {
		return false, err
	}
	start := pulseActivityStart(now, window.From.Location())
	list.From, list.Zone = &start, window.Zone
	a := &pulseActivity{}
	list.Activity = a
	for i := range a.Days {
		a.Days[i] = start.AddDate(0, 0, i).Format(time.DateOnly)
	}
	if s.pulseProgressAvailable(ctx) {
		// One Core operation computes all seven counts. A busy day may have
		// many more closures than fit in the bounded task detail list.
		roots := make([]gql.Query, pulseDays)
		for i := range roots {
			day := start.AddDate(0, 0, i)
			roots[i] = s.pulseClosureCounts(ctx, owner, day, pulseDayEnd(day, now)).As("day" + strconv.Itoa(i))
		}
		out, err := s.internalStoreResults(ctx, gql.Roots(roots...))
		if err != nil {
			return false, err
		}
		a.Verified, a.Unchecked = make([]int64, pulseDays), make([]int64, pulseDays)
		for i := range roots {
			raw, ok := out["day"+strconv.Itoa(i)]
			if !ok {
				return false, errors.New("missing Pulse task counts")
			}
			rows, err := decodeInternalStoreRows(raw)
			if err != nil {
				return false, err
			}
			a.Verified[i], a.Unchecked[i] = pulseClosureTotals(rows)
		}
	}
	if ns == "" && s.canReadRunActivity(ctx) {
		// Source-backed turns need their parent grant checked before counting.
		// Never graph a truncated population or treat a stopped run as failed.
		turns, more, err := s.ownerSettledTurns(ctx, pulseCompletedRuns(start, now), pulseScanLimit)
		if err != nil || more {
			return true, err
		}
		completed, failed := make([]int64, pulseDays), make([]int64, pulseDays)
		for _, turn := range turns {
			at := pulseTime(turn.finished)
			if at == nil {
				return true, nil
			}
			day := at.In(start.Location()).Format(time.DateOnly)
			for i, date := range a.Days {
				if day == date {
					if turn.status == runStatusDone {
						completed[i]++
					} else {
						failed[i]++
					}
					break
				}
			}
		}
		a.Completed, a.Failed = completed, failed
	}
	return false, nil
}

func pulseCompletedRuns(start, end time.Time) gql.Predicate {
	return gql.And(pulseTimeWindow("finished_at", start, end), gql.In("status", []string{runStatusDone, runStatusFailed}))
}
