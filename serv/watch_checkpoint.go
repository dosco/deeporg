package serv

import (
	"context"
	"database/sql"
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
	account, owner := stringMapValue(event, "account_id"), stringMapValue(event, "owner_id")
	err = s.writeWithWatchEventRevision(ctx, account, owner, write, insert)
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
		stringMapValue(existing, "owner_id") != owner || stringMapValue(existing, "account_id") != account {
		return false, false, err
	}
	err = s.writeWithWatchEventRevision(ctx, account, owner, write)
	if errors.Is(err, core.ErrMatchCount) {
		return false, false, nil
	}
	return err == nil, false, err
}

func (s *graphjinService) writeWithWatchEventRevision(ctx context.Context, account, owner string, write gql.Query, rest ...gql.Query) error {
	var opts *sql.TxOptions
	_, kind, _, _ := s.artifactDB()
	if kind == "mysql" || kind == "mariadb" {
		// Core's MySQL match plan protects the selected range at this isolation.
		opts = &sql.TxOptions{Isolation: sql.LevelSerializable}
	}
	return s.writeWithWorkRevision(ctx, "watch_events", account, owner, opts, func(ctx context.Context, _ *sql.Tx) error {
		_, err := s.internalStoreResult(ctx, gql.ChangeSet(write, rest...))
		return err
	})
}
