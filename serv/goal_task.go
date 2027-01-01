package serv

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

type goalTaskKey struct{}

type goalTaskBinding struct {
	ID  string `json:"id"`
	Pin string `json:"pin"`
}

func (s *graphjinService) currentGoalTask(ctx context.Context, owner, account, id string) (string, error) {
	return s.currentTaskPin(ctx, owner, account, id, "")
}

func (s *graphjinService) currentTaskPin(ctx context.Context, owner, account, id, bot string) (string, error) {
	if !s.canReadReviewTask(ctx) || !systemRootAllowed(s.conf(), taskEntriesRootTable, systemActionRead, runtimeRoleClass(ctx)) {
		return "", errTaskNotFoundOrClosed
	}
	row, err := s.internalTaskStoreRow(ctx, id)
	if err != nil {
		return "", err
	}
	// A saved Blueprint already chose its bot. A new grant cannot
	// substitute a different one, even for a task the issuer owns.
	if bot != "" && strings.HasPrefix(id, "task:bp_") {
		a, ok := blueprintAssignment(ctx, "", row)
		if !ok || participantBotID(ctx, a.Mapping.Profile) != bot {
			return "", errTaskNotFoundOrClosed
		}
	}
	if pin := taskReviewPin(row, owner, account); pin != "" {
		return pin, nil
	}
	return "", errTaskNotFoundOrClosed
}

func goalTaskFromApproval(row map[string]any) goalTaskBinding {
	var details struct {
		Task goalTaskBinding `json:"task"`
	}
	_ = json.Unmarshal([]byte(stringMapValue(row, "summary_json")), &details)
	return details.Task
}

func (s *graphjinService) recordTaskGoal(ctx context.Context, row map[string]any, change approvalChange) {
	task := goalTaskFromApproval(row)
	if task.ID == "" {
		return
	}
	body := change.message
	detail := map[string]string{"approval_id": stringMapValue(row, "id")}
	if change.status == approvalStatusExecuted {
		body = "The approved plan reached its requested row state. The task's saved verification still determines whether the task can close."
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		current, err := s.internalTaskStoreRow(check, task.ID)
		if err == nil && task.Pin == taskReviewPin(current, stringMapValue(row, "owner_id"), stringMapValue(row, "account_id")) {
			spec, err := parseTaskVerifySpec(jsonMapString(current, "verify_json"))
			if err == nil && spec.RecheckWindow == 0 {
				verdict, err := s.runTaskVerification(check, spec)
				if err == nil {
					entry := taskVerificationEntrySpec(task.ID, spec, verdict, 0)
					body += " " + entry.Body
					detail["verification"] = entry.Status
					detail["verification_hash"] = spec.Hash
				}
			}
		}
	}
	_, _, err := newTaskControlPlane(s).appendTaskEntry(ctx, taskEntrySpec{
		TaskID: task.ID, Origin: "agent_run", Status: change.status, Body: body,
		TraceID: stringMapValue(row, "id"), DetailJSON: mustMarshalString(detail),
	})
	if err != nil && s.log != nil {
		s.log.Warnf("could not record the goal result for task %s: %v", task.ID, err)
	}
}
