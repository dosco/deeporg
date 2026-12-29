package serv

import (
	"context"
	"strings"
	"testing"
	"time"

	gjagent "github.com/dosco/graphjin/agent/v4"
)

// A follow-up the lead schedules runs once in its conversation, with the
// lead's note as the instruction, and then leaves nothing behind.
func TestFollowUpRunsOnceInItsThread(t *testing.T) {
	svc := newSQLiteThreadService(t)
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Invoice 42 has been paid."}}
	withScriptedAgentRunner(t, runner)
	ctx := threadUserCtx("user_1")
	thread, err := svc.createThread(ctx, threadSpec{Title: "billing"})
	if err != nil {
		t.Fatal(err)
	}
	threadID := stringFromAny(thread["id"])
	scheduler := followUpScheduler{service: svc}

	if _, err := scheduler.ScheduleFollowUp(ctx, time.Now().Add(time.Hour), "Check invoice 42."); err == nil || !strings.Contains(err.Error(), "conversation") {
		t.Fatalf("no thread err = %v", err)
	}
	runCtx := withRunThread(ctx, threadID, "run_1")
	if _, err := scheduler.ScheduleFollowUp(runCtx, time.Now().Add(40*24*time.Hour), "Too far."); err == nil {
		t.Fatal("a follow-up more than 30 days ahead must be refused")
	}
	followUp, err := scheduler.ScheduleFollowUp(runCtx, time.Now().Add(2*time.Hour), "Check whether invoice 42 was paid.")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := scheduler.ScheduleFollowUp(runCtx, time.Now().Add(time.Duration(3+i)*time.Hour), "Another check."+string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := scheduler.ScheduleFollowUp(runCtx, time.Now().Add(6*time.Hour), "A fourth."); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("fourth follow-up err = %v", err)
	}

	db := svc.dbs()["app"]
	due := time.Now().UTC().Truncate(time.Minute)
	if _, err := db.Exec(`UPDATE "_graphjin_watches" SET next_fire_at = ? WHERE id = ?`, formatWatchFireTime(due), followUp.ID); err != nil {
		t.Fatal(err)
	}
	if sweep, err := svc.sweepWatchSchedules(ctx, due.Add(time.Second)); err != nil || sweep.Fired != 1 {
		t.Fatalf("sweep fired=%d err=%v", sweep.Fired, err)
	}
	if err := svc.processPendingWatchDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	if runner.req.Instruction != "Check whether invoice 42 was paid." {
		t.Fatalf("follow-up instruction = %q", runner.req.Instruction)
	}
	messages, _ := svc.threadMessages(ctx, threadID)
	if len(messages) != 2 || messages[0]["content"] != "Follow-up: Check whether invoice 42 was paid." || messages[1]["content"] != "No change was proposed.\n\nInvoice 42 has been paid." {
		t.Fatalf("thread = %v", messages)
	}
	if row, _ := svc.internalWatchStoreRow(ctx, followUp.ID); row != nil {
		t.Fatal("a delivered follow-up must be deleted")
	}
	if _, err := scheduler.ScheduleFollowUp(runCtx, time.Now().Add(6*time.Hour), "A fourth."); err != nil {
		t.Fatalf("a delivered follow-up should free its slot: %v", err)
	}
}

func TestFollowUpRetainsMentionedBotWithoutChangingThread(t *testing.T) {
	s := newSQLiteThreadService(t)
	s.conf().Memory.Enabled = true
	ctx := profileUserCtx("alice", "acct_1")
	cp := newArtifactControlPlane(s)
	home := stringMapValue(addProfile(t, cp, ctx, "Home", "Home desk"), "id")
	mentioned := stringMapValue(addProfile(t, cp, ctx, "Ops", "Check orders"), "id")
	for id, note := range map[string]string{home: "Home only", mentioned: "Ops only"} {
		if _, err := s.saveBotMemory(ctx, id, note); err != nil {
			t.Fatal(err)
		}
	}
	thread, err := s.createThread(ctx, threadSpec{Title: "billing", Profile: home})
	if err != nil {
		t.Fatal(err)
	}
	tid := stringMapValue(thread, "id")
	turn := withRunThreadProfile(withRunThread(ctx, tid, "run_1"), mentioned)
	follow, err := (followUpScheduler{service: s}).ScheduleFollowUp(turn, time.Now().Add(time.Hour), "Check order 42.")
	if err != nil {
		t.Fatal(err)
	}
	runner := &scriptedAgentRunner{resp: gjagent.Response{Status: gjagent.StatusAnswered, Answer: "Checked."}}
	withScriptedAgentRunner(t, runner)
	due := time.Now().UTC().Truncate(time.Minute)
	if _, err := s.dbs()["app"].Exec(`UPDATE "_graphjin_watches" SET next_fire_at = ? WHERE id = ?`, formatWatchFireTime(due), follow.ID); err != nil {
		t.Fatal(err)
	}
	if sweep, err := s.sweepWatchSchedules(ctx, due.Add(time.Second)); err != nil || sweep.Fired != 1 {
		t.Fatal(sweep, err)
	}
	if err := s.processPendingWatchDeliveries(ctx); err != nil || runner.req.Profile == nil || runner.req.Profile.Name != "Ops" {
		t.Fatal(err, runner.req.Profile)
	}
	notes, err := (graphLeadStore{s: s}).RecallMemories(context.WithoutCancel(runner.ctx), "", 5)
	if err != nil || len(notes) != 1 || notes[0].Content != "Ops only" {
		t.Fatal(notes, err)
	}
	if row, err := s.ownedThreadStoreRow(ctx, tid); err != nil || stringMapValue(row, "profile") != home {
		t.Fatal(row, err)
	}
}
