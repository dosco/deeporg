package serv

import (
	"context"
	"maps"
	"time"

	"github.com/dosco/graphjin/core/v4/gql"
)

// An approval owns one half-open waiting interval in UTC microseconds.
// The effective expiry closes it even if nobody ever opens the request.
// Only the first guarded transition out of pending may shorten it. The
// execution receipt and retry lease can change decided_at independently.
// [0,0) is intentionally empty for automatic writes and unknown history.
const approvalWaitFields = "origin_bot_id origin_blueprint origin_revision wait_from_us wait_until_us wait_end"

// Capture the assigned actor and definition at proposal time. A bot ID is
// attribution only and never authorizes a read or a decision.
type approvalSource struct {
	bot, blueprint, revision string
}

func (a approvalSource) stamp(row map[string]any) {
	row["origin_bot_id"], row["origin_blueprint"], row["origin_revision"] = a.bot, a.blueprint, a.revision
}

func inheritedApprovalSource(parent map[string]any) approvalSource {
	return approvalSource{
		bot:       stringMapValue(parent, "origin_bot_id"),
		blueprint: stringMapValue(parent, "origin_blueprint"),
		revision:  stringMapValue(parent, "origin_revision"),
	}
}

// Use the same insert in ordinary writes, transactions and change sets.
// Never recover a speaker from the current thread or a mutable assignment.
func (s *graphjinService) approvalInsert(ctx context.Context, input map[string]any) gql.Query {
	row := maps.Clone(input)
	if _, assigned := row["origin_bot_id"]; !assigned {
		ref := runThreadFrom(ctx)
		bot := stringMapValue(row, "profile")
		if ref.bot != "" && ref.threadID != "" && ref.threadID == stringMapValue(row, "thread_id") && ref.runID == stringMapValue(row, "run_id") {
			bot = ref.bot
		}
		if bot == "default" {
			bot = primaryBotID(stringMapValue(row, "account_id"), stringMapValue(row, "owner_id"))
		}
		row["origin_bot_id"] = bot
	}
	if row["status"] == approvalStatusPending {
		from, err := time.Parse(time.RFC3339Nano, stringMapValue(row, "created_at"))
		until, endErr := time.Parse(time.RFC3339Nano, stringMapValue(row, "expires_at"))
		if lease := storedApprovalWatchLease(row); lease != nil && !lease.Expires.IsZero() && lease.Expires.Before(until) {
			until = lease.Expires
		}
		if err == nil && endErr == nil && from.UnixMicro() > 0 && from.Before(until) {
			row["wait_from_us"], row["wait_until_us"], row["wait_end"] = from.UnixMicro(), until.UnixMicro(), approvalStatusExpired
		}
	}
	return s.storeQuery("approvals", "id").Insert(row)
}

func (s *graphjinService) insertApproval(ctx context.Context, row map[string]any) error {
	_, err := s.internalStoreRows(ctx, s.approvalInsert(ctx, row))
	return err
}

func approvalWaitEnd(row map[string]any, status, decided string) (int64, string) {
	from, until := int64MapValue(row, "wait_from_us"), int64MapValue(row, "wait_until_us")
	at, err := time.Parse(time.RFC3339Nano, decided)
	if from <= 0 || until < from || err != nil {
		return 0, ""
	}
	if status == approvalStatusExpired || at.UnixMicro() >= until {
		return until, approvalStatusExpired
	}
	return max(from, at.UnixMicro()), status
}
