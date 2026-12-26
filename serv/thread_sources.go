package serv

import (
	"context"
	"errors"

	"github.com/dosco/graphjin/core/v4"
)

const threadChannelNotification = "notification"

var errThreadSourceUnavailable = errors.New("The source for this conversation is no longer available to you.")

// Bind a sourced conversation to the original grant and its data scope.
// The agent may have read other sources while answering a follow-up.
func notificationThreadID(ctx context.Context, owner, account, role, notificationID string) string {
	if sources := workspaceScope(ctx).sources; sources != nil {
		return "th_" + reviewKey(threadChannelNotification, account, owner, localAccountInstance(ctx), role, notificationID, mustMarshalString(sources))
	}
	return "th_" + reviewKey(threadChannelNotification, account, owner, localAccountInstance(ctx), role, notificationID)
}

func (s *graphjinService) canOpenNotificationThread(ctx context.Context) bool {
	return s.threadsEnabled() && s.conf().agentEnabled() &&
		s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionInsert) && s.canReadThreadSource(ctx)
}

func (s *graphjinService) canReadThreadSource(ctx context.Context) bool {
	return s.nativeSystemRootAccess(ctx, threadsRootTable, systemActionRead) &&
		s.nativeSystemRootAccess(ctx, threadMessagesRootTable, systemActionRead)
}

func (s *graphjinService) openNotificationThread(ctx context.Context, notificationID string) (map[string]any, error) {
	if !s.canOpenNotificationThread(ctx) {
		return nil, errThreadNotFound
	}
	if _, err := s.openNotificationContent(ctx, notificationID); err != nil {
		return nil, errThreadSourceUnavailable
	}
	owner, _ := artifactUserID(ctx)
	account, role := workAccountID(ctx), runtimeRoleClass(ctx)
	id := notificationThreadID(ctx, owner, account, role, notificationID)
	row, err := s.threadStoreRow(ctx, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		thread, err := s.createThread(ctx, threadSpec{
			ID: id, Title: "Inbox conversation", Channel: threadChannelNotification, ChannelRef: notificationID,
		})
		if err == nil {
			return thread, nil
		}
		// A second click or replica may have created the same thread.
		if row, _ = s.threadStoreRow(ctx, id); row == nil {
			return nil, err
		}
	}
	if !threadHasSource(row) || !s.threadMetadataAllowed(ctx, row, owner, account) ||
		stringMapValue(row, "channel_ref") != notificationID || stringMapValue(row, "owner_role") != role {
		return nil, errThreadNotFound
	}
	if stringMapValue(row, "status") == "archived" {
		return s.updateThread(ctx, id, map[string]any{"status": "open"})
	}
	return threadAPIRow(row), nil
}

func threadHasSource(thread map[string]any) bool {
	return stringMapValue(thread, "channel") == threadChannelNotification
}

// Sourced transcripts inherit the current access requirements of the source,
// including for administrative readers. The role used for prior replies must
// still match because those replies can contain other rows the agent read.
func (s *graphjinService) threadSource(ctx context.Context, thread map[string]any) (notificationContent, error) {
	if !threadHasSource(thread) {
		return notificationContent{}, nil
	}
	owner, _ := artifactUserID(ctx)
	if !core.SourceAccessStillCurrent(ctx) || !s.threadMetadataAllowed(ctx, thread, owner, workAccountID(ctx)) || runtimeRoleClass(ctx) != stringMapValue(thread, "owner_role") ||
		!s.canReadThreadSource(ctx) {
		return notificationContent{}, errThreadSourceUnavailable
	}
	content, err := s.openNotificationContent(ctx, stringMapValue(thread, "channel_ref"))
	if err != nil {
		return notificationContent{}, errThreadSourceUnavailable
	}
	return content, nil
}

// A GraphQL request can fetch the same thread, its messages and its runs.
// Share the access decision within that request, and resolve it anew on
// subsequent requests.
func (s *graphjinService) threadSourceCheck(ctx context.Context) func(map[string]any) bool {
	checked := map[string]bool{}
	return func(thread map[string]any) bool {
		if !threadHasSource(thread) {
			return true
		}
		id := stringMapValue(thread, "id")
		if allowed, ok := checked[id]; ok {
			return allowed
		}
		_, err := s.threadSource(ctx, thread)
		checked[id] = err == nil
		return err == nil
	}
}
