package serv

import (
	"context"
	"errors"

	"github.com/dosco/graphjin/core/v4"
	"github.com/dosco/graphjin/core/v4/gql"
)

func (s *graphjinService) commitWatchCheckpoint(ctx context.Context, write gql.Query) (bool, error) {
	_, err := s.internalStoreResult(ctx, write)
	if errors.Is(err, core.ErrMatchCount) {
		return false, nil
	}
	return err == nil, err
}

// The guarded checkpoint is first so a stale worker cannot publish an event.
// Older versions could leave an event without its checkpoint. In that case
// the unique event key lets the worker finish just the guarded checkpoint.
func (s *graphjinService) commitWatchEvent(ctx context.Context, write gql.Query, event map[string]any) (claimed, inserted bool, err error) {
	insert := s.storeQuery("watch_events", "id").As("event").Insert(event)
	_, err = s.internalStoreResult(ctx, gql.ChangeSet(write, insert))
	if err == nil {
		return true, true, nil
	}
	if errors.Is(err, core.ErrMatchCount) {
		return false, false, nil
	}
	existing, readErr := s.internalWatchEventStoreRow(ctx, stringMapValue(event, "id"))
	if readErr != nil {
		return false, false, readErr
	}
	if existing == nil || stringMapValue(existing, "watch_id") != stringMapValue(event, "watch_id") ||
		stringMapValue(existing, "owner_id") != stringMapValue(event, "owner_id") ||
		stringMapValue(existing, "account_id") != stringMapValue(event, "account_id") {
		return false, false, err
	}
	claimed, err = s.commitWatchCheckpoint(ctx, write)
	return claimed, false, err
}
