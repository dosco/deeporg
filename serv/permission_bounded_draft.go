package serv

import (
	"context"
	"fmt"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

func (s *graphjinService) planBoundPermission(ctx context.Context, caller workspaceGrant, in permissionIntent, key string) (permissionCommand, gjagent.PermissionReview, workspaceGrant, error) {
	var review gjagent.PermissionReview
	approver := caller
	deadline, err := time.Parse(time.RFC3339, in.Expires)
	if err != nil || in.Purpose == "" {
		return permissionCommand{}, review, approver, errPermissionInput
	}
	command := permissionCommand{Request: key, Expires: deadline.Unix(), Purpose: in.Purpose, Limit: 1}
	member := caller.member
	approverCtx := ctx
	switch in.Kind {
	case "section":
		if in.Limit < 1 {
			return command, review, approver, errPermissionInput
		}
		d := s.workspaceDirectory
		parent, err := d.permission(ctx, d.db, member.ID, in.Grant)
		if err != nil || parent.Kind != sectionPreviewGrant || parent.Recipient != member.MembershipID {
			return command, review, approver, errAccessResourceUnavailable
		}
		approver, err = d.grant(ctx, parent.issuer(), member.account())
		if err != nil {
			return command, review, approver, errAccessResourceUnavailable
		}
		approverCtx = s.ownerContext(ctx, parent.issuer(), accountRoleUser, member.account())
		command.Action, command.Parent, command.Recipient, command.Limit = "issue_section", parent.ID, member.owner(), in.Limit
		review.Title = "Request a private report section"
		// The preview name is the owner's approved public label. Never use
		// the original block title, document name or capture in a request.
		limits := fmt.Sprintf("%d private opens before %s.", in.Limit, deadline.UTC().Format(time.RFC3339))
		if in.Limit == 1 {
			limits = "One private open before " + deadline.UTC().Format(time.RFC3339) + "."
		}
		review.Effects = []gjagent.PermissionEffect{
			{Label: "Section", Text: parent.Name},
			{Label: "Preview ID", Text: parent.ID},
			{Label: "Recipient", Text: permissionPersonLabel("", member.owner())},
			{Label: "Limits", Text: limits},
			{Label: "Scope", Text: "Only the section linked to this preview. No export or forwarding permission."},
		}
	case "bot_check":
		bot, err := s.permissionBotID(ctx, in.Bot)
		if err != nil {
			return command, review, approver, errAccessResourceUnavailable
		}
		command.Action = "issue_bot_check"
		command.BotCheck = &botPermissionTarget{Bot: bot, Task: in.Task, Source: in.Source, Ticket: in.Record}
		review.Title = "Check one ticket for the selected bot task"
		review.Effects = []gjagent.PermissionEffect{
			{Label: "Task", Text: in.Task + " · " + in.Bot},
			{Label: "Scope", Text: fmt.Sprintf("Check whether ticket %s in %s is overdue. One check before %s.", in.Record, in.Source, deadline.UTC().Format(time.RFC3339))},
			{Label: "Data used", Text: "The check reads status and due_at. It compares the due time with the current time and cannot edit the ticket."},
			{Label: "Result", Text: "Only you receive the yes or no result in My access. The bot cannot see the ticket or save this result to memory."},
		}
	default:
		return command, review, approver, errPermissionInput
	}
	planned, err := s.changePermission(approverCtx, permissionMemberActor(approver.member), command, true)
	if err != nil {
		return command, review, approver, err
	}
	if planned.Review == "" || planned.Duplicate {
		return command, review, approver, errWorkspacePolicyConflict
	}
	command.Review = planned.Review
	return command, review, approver, nil
}
