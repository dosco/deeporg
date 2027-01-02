package serv

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBlueprintTeamShare(t *testing.T) {
	for _, template := range []string{"overdue-invoices", "ticket-backlog", "published-count"} {
		t.Run(template, func(t *testing.T) {
			testBlueprintTeamShare(t, template)
		})
	}
}

func TestBlueprintSharedCorrections(t *testing.T) {
	s, db, _ := newMetricFixture(t, func(c *Config) {
		workMetricConfig(c)
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	}, `CREATE TABLE tickets(id INTEGER PRIMARY KEY, state TEXT);
		INSERT INTO tickets VALUES(1,'open'),(2,'open'),(3,'closed');`)
	d := s.workspaceDirectory
	st, err := initSQLAuthStore(t.Context(), db, d.dbType, d.schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	orgTeamDefault(t, s, "Finance", "count tickets where state = open")
	ownerContext := func() context.Context { return scopedMetricMember(t, s, "publisher", "org", "Finance") }
	peerContext := func() context.Context { return scopedMetricMember(t, s, "adopter", "org", "Finance") }
	scopedMetricMember(t, s, "other", "org", "Finance")
	owner, peer := ownerContext(), peerContext()
	member := owner.Value(workspaceContextKey{}).(workspaceMembership)
	recipient := peer.Value(workspaceContextKey{}).(workspaceMembership)
	policy, err := d.currentPolicy(t.Context(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = []workspaceTeam{{ID: "support", Name: "Support", Members: map[string]workspaceTeamRights{
		member.owner(): {Publish: true}, recipient.owner(): {},
	}}}
	if _, err := d.savePolicy(t.Context(), member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	owner, peer = ownerContext(), peerContext()
	other := scopedMetricMember(t, s, "other", "org", "Finance")

	h := &HttpService{}
	h.Store(s)
	post := func(ctx context.Context, cmd blueprintCommand, status int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", routeAgentProfiles+"/blueprints", strings.NewReader(mustMarshalString(cmd))).WithContext(ctx)
		h.apiV1AgentProfiles("").ServeHTTP(w, r)
		if w.Code != status || out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s: %d %s", cmd.Action, w.Code, w.Body.String())
		}
	}
	release := func(ctx context.Context) blueprintTeamView {
		t.Helper()
		view, err := s.blueprintTeamView(ctx, "")
		if err != nil || len(view.Releases) != 1 {
			t.Fatal(view, err)
		}
		return view.Releases[0]
	}
	file, err := makeBlueprintFile("ticket-backlog", "queue-target", 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveBlueprintDraft(owner, "", blueprintDraft{File: file}); err != nil {
		t.Fatal(err)
	}
	var review blueprintTeamResponse
	share := blueprintCommand{Action: "review_team_share", Name: "queue-target", Expected: file.Digest,
		TeamShare: &blueprintTeamAction{blueprintAudience: blueprintAudience{Team: "team:support"}}}
	post(owner, share, 200, &review)
	share.Action, share.Review = "share_team", review.Review
	post(owner, share, 200, nil)
	original := release(peer)
	adopt := blueprintCommand{Action: "review_team_copy", TeamShare: &blueprintTeamAction{ID: original.ID, Version: original.Version, Name: "local-tickets"}}
	post(peer, adopt, 200, &review)
	adopt.Action, adopt.Review = "adopt_team", review.Review
	post(peer, adopt, 200, nil)
	localMaximum := 5
	local := applyRelease(t, s, peer, blueprintCommand{Name: "local-tickets", Maximum: &localMaximum, Change: &blueprintChange{Operation: "customize"}})
	m := blueprintBot(t, s, peer)
	pubs, err := s.blueprintPublications(peer, "")
	if err != nil || len(pubs) != 1 {
		t.Fatal(pubs, err)
	}
	m.Name, m.Release, m.Publication = "local-tickets", local.Digest, blueprintPublicationID(pubs[0])
	var preview, assignment blueprintReport
	post(peer, blueprintCommand{Action: "preview", Mapping: m}, 200, &preview)
	post(peer, blueprintCommand{Action: "activate", Mapping: m, Review: preview.Review}, 200, &assignment)
	if assignment.Task == "" || assignment.Passed || assignment.Value != "2" {
		t.Fatal(assignment)
	}

	maximum := 7
	suggest := blueprintCommand{Action: "suggest_correction", TeamShare: &blueprintTeamAction{ID: original.ID, Version: original.Version}, Maximum: &maximum}
	post(other, suggest, 409, nil)
	post(owner, suggest, 409, nil)
	post(peer, suggest, 200, nil)
	post(peer, suggest, 200, nil)
	pending := release(owner)
	if len(pending.Corrections) != 1 || pending.Maximum != 3 || !pending.CanReview || !release(peer).Corrections[0].Mine {
		t.Fatal(pending)
	}
	correction := blueprintCommand{Action: "review_correction",
		TeamShare: &blueprintTeamAction{ID: original.ID, Version: original.Version, Correction: pending.Corrections[0].ID}}
	post(peer, correction, 409, nil)
	post(other, correction, 409, nil)
	post(owner, correction, 200, &review)
	if review.File == nil || review.File.Maximum != 7 || review.Review == "" {
		t.Fatal(review)
	}
	correction.Action = "publish_correction"
	post(owner, correction, 409, nil)
	correction.Review = review.Review
	post(owner, correction, 200, nil)
	post(owner, correction, 200, nil)
	updated := release(peer)
	if updated.ID != original.ID || updated.Version == original.Version || updated.Maximum != 7 || len(updated.Corrections) != 0 {
		t.Fatal(updated)
	}
	ownerLibrary, err := s.blueprintLibrary(owner, "")
	if err != nil || ownerLibrary.Drafts[0].File.Digest != file.Digest {
		t.Fatal(ownerLibrary, err)
	}

	upgrade := blueprintCommand{Action: "compare", Name: "local-tickets", Expected: updated.Version, Change: &blueprintChange{Operation: "shared_update"}}
	var comparison blueprintComparison
	post(peer, upgrade, 200, &comparison)
	if !comparison.Conflict || *comparison.Base != 3 || comparison.Current != 5 || *comparison.Incoming != 7 || comparison.Review != "" {
		t.Fatal(comparison)
	}
	upgrade.Change.Resolution = "local"
	post(peer, upgrade, 200, &comparison)
	upgrade.Action, upgrade.Review = "apply", comparison.Review
	post(peer, upgrade, 200, nil)
	post(peer, upgrade, 200, nil)
	peerLibrary, err := s.blueprintLibrary(peer, "")
	if err != nil || peerLibrary.Drafts[0].File.Maximum != 5 || peerLibrary.Drafts[0].TeamOrigin.Version != updated.Version || len(peerLibrary.Drafts) != 1 {
		t.Fatal(peerLibrary, err)
	}

	// An update that changes the private digest keeps the earlier assignment's
	// report definition and threshold available through history.
	maximum = 8
	suggest.TeamShare.Version = updated.Version
	post(peer, suggest, 200, nil)
	pending = release(owner)
	correction.Action, correction.Review = "review_correction", ""
	correction.TeamShare.Version, correction.TeamShare.Correction = updated.Version, pending.Corrections[0].ID
	post(owner, correction, 200, &review)
	correction.Action, correction.Review = "publish_correction", review.Review
	post(owner, correction, 200, nil)
	latest := release(peer)
	upgrade.Action, upgrade.Review, upgrade.Expected = "compare", "", latest.Version
	upgrade.Change.Resolution = "incoming"
	post(peer, upgrade, 200, &comparison)
	upgrade.Action, upgrade.Review = "apply", comparison.Review
	post(peer, upgrade, 200, nil)
	peerLibrary, err = s.blueprintLibrary(peer, "")
	if err != nil || peerLibrary.Drafts[0].File.Maximum != 8 || peerLibrary.Drafts[0].File.Digest == local.Digest {
		t.Fatal(peerLibrary, err)
	}
	var rerun blueprintReport
	post(peer, blueprintCommand{Action: "run", Task: assignment.Task}, 200, &rerun)
	if rerun.Task != assignment.Task || rerun.Value != "2" || rerun.Passed {
		t.Fatal(rerun)
	}
	row, err := s.internalTaskStoreRow(peer, assignment.Task)
	binding, valid := blueprintAssignment(peer, "", row)
	if err != nil || !valid || binding.Mapping != m || binding.Origin != original.blueprintTeamOrigin {
		t.Fatal("the earlier assignment changed", binding, err)
	}
	runs, err := s.runningBlueprints(peer, "")
	if err != nil || len(runs) != 1 || runs[0].Task != assignment.Task ||
		runs[0].SharedVersion != original.Version || runs[0].Checks != 2 || runs[0].Within != 0 {
		t.Fatal(runs, err)
	}
	for _, version := range []string{original.Version, updated.Version, latest.Version} {
		view, err := s.blueprintTeamHistory(owner, "", original.ID, version, "")
		if err != nil || len(view.Versions) != 3 || len(view.Adopters) != 1 || view.Adopters[0].Member != recipient.owner() {
			t.Fatalf("adoption for %s: %+v %v", version, view, err)
		}
	}
	if _, err := s.blueprintTeamHistory(peer, "", original.ID, original.Version, ""); err == nil {
		t.Fatal("recipient saw the publisher's adoption roster")
	}

	maximum = 9
	suggest.TeamShare.Version = latest.Version
	post(peer, suggest, 200, nil)
	pending = release(owner)
	correction.Action, correction.Review = "review_correction", ""
	correction.TeamShare.Version, correction.TeamShare.Correction = latest.Version, pending.Corrections[0].ID
	post(owner, correction, 200, &review)
	stale := review.Review
	maximum = 10
	post(peer, suggest, 200, nil)
	correction.Action, correction.Review = "publish_correction", stale
	post(owner, correction, 409, nil)
	pending = release(owner)
	correction.Action, correction.TeamShare.Correction = "review_correction", pending.Corrections[0].ID
	post(owner, correction, 200, &review)
	policy, err = d.currentPolicy(t.Context(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(policy.Teams[0].Members, recipient.owner())
	if _, err := d.savePolicy(t.Context(), member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	owner, peer = ownerContext(), peerContext()
	correction.Action, correction.Review = "publish_correction", review.Review
	post(owner, correction, 409, nil)
	correction.Action = "review_correction"
	post(owner, correction, 409, nil)
	upgrade.Action = "compare"
	post(peer, upgrade, 409, nil)
	if release(owner).Version != latest.Version {
		t.Fatal("a removed member's suggestion changed the shared version")
	}
	correction.Action = "dismiss_correction"
	post(owner, correction, 200, nil)
	if len(release(owner).Corrections) != 0 {
		t.Fatal("the publisher could not clear a stale suggestion")
	}
	rollback := blueprintCommand{Action: "review_team_rollback", Expected: original.Version,
		TeamShare: &blueprintTeamAction{ID: original.ID, Version: latest.Version}}
	var plan blueprintTeamResponse
	post(peer, rollback, 409, nil)
	post(owner, rollback, 200, &plan)
	if plan.Review == "" || len(plan.Changes) != 1 || plan.Changes[0] != (blueprintFieldChange{Field: "Suggested maximum", Before: "8", After: "3"}) {
		t.Fatal(plan)
	}
	rollback.Action = "rollback_team"
	post(owner, rollback, 409, nil)
	rollback.Review = plan.Review
	post(owner, rollback, 200, nil)
	post(owner, rollback, 200, nil)
	restored := release(owner)
	if restored.Maximum != original.Maximum || restored.Digest != original.Digest || restored.Version == original.Version || restored.Version == latest.Version {
		t.Fatal(restored)
	}
	raw, err := s.internalTaskStoreRow(peer, assignment.Task)
	if err != nil || raw["snapshot_json"] != row["snapshot_json"] {
		t.Fatal("shared rollback rewrote the assignment", raw, err)
	}
	post(owner, blueprintCommand{Action: "withdraw_team", TeamShare: &blueprintTeamAction{ID: restored.ID, Version: restored.Version}}, 200, nil)
	archived, err := s.blueprintTeamView(owner, "")
	if err != nil || len(archived.Archived) != 1 || len(archived.Releases) != 0 {
		t.Fatal(archived, err)
	}
	if archived, err := s.blueprintTeamView(peer, ""); err != nil || len(archived.Archived) != 0 || len(archived.Releases) != 0 {
		t.Fatal(archived, err)
	}
	rollback = blueprintCommand{Action: "review_team_rollback", Expected: restored.Version,
		TeamShare: &blueprintTeamAction{ID: restored.ID, Version: restored.Version}}
	post(owner, rollback, 200, &plan)
	rollback.Action, rollback.Review = "rollback_team", plan.Review
	post(owner, rollback, 200, nil)
	if reopened := release(owner); reopened.Version == restored.Version || reopened.Digest != restored.Digest {
		t.Fatal(reopened)
	}
}

func testBlueprintTeamShare(t *testing.T, template string) {
	s, db, _ := newMetricFixture(t, func(c *Config) {
		workMetricConfig(c)
		c.Core.Identity.GroupClaims = []string{"departments"}
		c.Serv.Auth = Auth{Type: "jwt", JWT: JWTConfig{Secret: sourceModeHTTPJWTSecret}}
	}, `CREATE TABLE bills(id INTEGER PRIMARY KEY, due DATE, region TEXT);
		INSERT INTO bills VALUES(1,'2026-01-01','west'),(2,'2026-01-03','east'),(3,'2026-01-04','east');`)
	d := s.workspaceDirectory
	st, err := initSQLAuthStore(t.Context(), db, d.dbType, d.schema, "test")
	if err != nil {
		t.Fatal(err)
	}
	s.accounts = &accountService{store: st}
	orgTeamDefault(t, s, "Finance", "count bills where region = west")
	orgTeamDefault(t, s, "Sales", "count bills where region = east")
	a := func() context.Context { return scopedMetricMember(t, s, "author", "org", "Finance") }
	b := func() context.Context { return scopedMetricMember(t, s, "adopter", "org", "Sales") }
	o := func() context.Context { return scopedMetricMember(t, s, "outsider", "org", "Sales") }
	o()
	foreign := scopedMetricMember(t, s, "outsider", "other", "Finance")
	author, adopter := a(), b()
	member := author.Value(workspaceContextKey{}).(workspaceMembership)
	recipient := adopter.Value(workspaceContextKey{}).(workspaceMembership)
	policy, err := d.currentPolicy(t.Context(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams = []workspaceTeam{{ID: "checks", Name: "Checks", Members: map[string]workspaceTeamRights{
		member.owner(): {Publish: true, Review: true}, recipient.owner(): {},
	}}}
	if _, err := d.savePolicy(t.Context(), member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	author, adopter = a(), b()
	outsider := o()
	h := &HttpService{}
	h.Store(s)
	request := func(ctx context.Context, method, query string, cmd blueprintCommand, status int, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, routeAgentProfiles+"/blueprints"+query, strings.NewReader(mustMarshalString(cmd))).WithContext(ctx)
		h.apiV1AgentProfiles("").ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %d: %s", cmd.Action, w.Code, w.Body.String())
		}
		if out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatal(w.Body.String())
		}
	}
	command := func(ctx context.Context, cmd blueprintCommand, status int) blueprintTeamResponse {
		t.Helper()
		var out blueprintTeamResponse
		request(ctx, "POST", "?view=team", cmd, status, &out)
		return out
	}
	directory := func(ctx context.Context) blueprintTeamResponse {
		t.Helper()
		var out blueprintTeamResponse
		request(ctx, "GET", "?view=team", blueprintCommand{}, 200, &out)
		return out
	}
	bind := func(ctx context.Context, name, digest string, max int) blueprintMapping {
		t.Helper()
		m := blueprintBot(t, s, ctx)
		pubs, err := s.blueprintPublications(ctx, "")
		if err != nil || len(pubs) != 1 {
			t.Fatal(pubs, err)
		}
		m.Name, m.Release, m.Publication, m.Maximum = name, digest, blueprintPublicationID(pubs[0]), max
		if template == "overdue-invoices" {
			m.Before, m.Date = "2026-02-01", "due"
		}
		return m
	}
	activate := func(ctx context.Context, mapping blueprintMapping, value string) blueprintReport {
		t.Helper()
		var preview, report, again blueprintReport
		request(ctx, "POST", "", blueprintCommand{Action: "preview", Mapping: mapping}, 200, &preview)
		if preview.Value != value {
			t.Fatal(preview)
		}
		cmd := blueprintCommand{Action: "activate", Mapping: mapping, Review: preview.Review}
		request(ctx, "POST", "", cmd, 200, &report)
		request(ctx, "POST", "", cmd, 200, &again)
		if report.Task == "" || report.Existing || !again.Existing || again.Task != report.Task {
			t.Fatal(report, again)
		}
		return report
	}
	maximum := 3
	lesson := blueprintCommand{Action: "teach", Name: "shared-check", Expected: "1", Maximum: &maximum}
	privateFields := []string{"west"}
	if template == "published-count" {
		var choices struct{ Sources []blueprintCountSource }
		request(author, "GET", "?view=agent", blueprintCommand{}, 200, &choices)
		if len(choices.Sources) != 1 || choices.Sources[0].Kind != "metric" {
			t.Fatal(choices)
		}
		lesson.Source = choices.Sources[0].ID
		privateFields = append(privateFields, lesson.Source)
	} else {
		m := bind(author, template, "", 8)
		lesson.Task = activate(author, m, "1").Task
		privateFields = append(privateFields, m.Profile, m.Skill, m.Publication, lesson.Task)
	}
	review, err := s.blueprintTransfer(author, "", lesson)
	if err != nil {
		t.Fatal(err)
	}
	lesson.Action, lesson.Review = "save", review.Review
	if _, err := s.blueprintTransfer(author, "", lesson); err != nil {
		t.Fatal(err)
	}
	private, err := s.blueprintLibrary(author, "")
	if err != nil || len(private.Drafts) != 1 {
		t.Fatal(private, err)
	}
	draft := private.Drafts[0]
	share := blueprintCommand{Action: "review_team_share", Name: lesson.Name, Expected: draft.File.Digest, TeamShare: &blueprintTeamAction{blueprintAudience: blueprintAudience{Team: "team:checks"}}}
	if len(directory(author).Teams) != 1 || len(directory(adopter).Teams) != 0 {
		t.Fatal("incorrect publishing teams")
	}
	command(adopter, share, 409)
	prepared := command(author, share, 200)
	if prepared.File == nil || prepared.Review == "" || len(directory(adopter).Releases) != 0 {
		t.Fatal(prepared)
	}
	share.Action = "share_team"
	command(author, share, 409)
	share.Review = prepared.Review
	if !command(author, share, 200).Saved {
		t.Fatal("publication did not save")
	}
	shared := directory(adopter)
	if len(shared.Releases) != 1 || shared.Releases[0].CanWithdraw {
		t.Fatal(shared)
	}
	if len(directory(outsider).Releases) != 0 || len(directory(foreign).Releases) != 0 {
		t.Fatal("release leaked outside team")
	}
	release := shared.Releases[0]
	copyIn := blueprintTeamAction{ID: release.ID, Version: release.Version}
	copyCmd := blueprintCommand{Action: "review_team_copy", TeamShare: &copyIn}
	command(outsider, copyCmd, 409)
	command(foreign, copyCmd, 409)
	command(adopter, blueprintCommand{Action: "withdraw_team", TeamShare: &copyIn}, 409)

	// An identically named private report cannot be replaced by adoption.
	if _, err := s.saveBlueprintDraft(adopter, "", draft); err != nil {
		t.Fatal(err)
	}
	trial := command(adopter, copyCmd, 200)
	copyCmd.Action, copyCmd.Review = "adopt_team", trial.Review
	command(adopter, copyCmd, 409)
	copyIn.Name = "my-shared-check"
	command(adopter, copyCmd, 409)
	copyCmd.Action = "review_team_copy"
	trial = command(adopter, copyCmd, 200)
	for _, secret := range privateFields {
		if strings.Contains(trial.File.text(), secret) {
			t.Fatalf("private field %q in release", secret)
		}
	}
	copyCmd.Action, copyCmd.Review = "adopt_team", trial.Review

	// Remove the audience before the recipient confirms their previous review.
	policy, err = d.currentPolicy(t.Context(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	delete(policy.Teams[0].Members, recipient.owner())
	if _, err := d.savePolicy(t.Context(), member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	command(adopter, copyCmd, 403)
	author, adopter = a(), b()
	command(adopter, copyCmd, 409)

	policy, err = d.currentPolicy(t.Context(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Teams[0].Members[recipient.owner()] = workspaceTeamRights{}
	if _, err := d.savePolicy(t.Context(), member.ID, 0, policy); err != nil {
		t.Fatal(err)
	}
	author, adopter = a(), b()
	command(adopter, copyCmd, 409)
	copyCmd.Action = "review_team_copy"
	trial = command(adopter, copyCmd, 200)
	copyCmd.Action, copyCmd.Review = "adopt_team", trial.Review
	if !command(adopter, copyCmd, 200).Saved || !command(adopter, copyCmd, 200).Saved {
		t.Fatal("duplicate adoption failed")
	}

	adopted, err := s.blueprintLibrary(adopter, "")
	if err != nil || len(adopted.Drafts) != 2 || adopted.Drafts[1].TeamOrigin == nil || adopted.Drafts[1].TeamOrigin.Digest != draft.File.Digest {
		t.Fatal(adopted, err)
	}
	local := bind(adopter, copyIn.Name, trial.File.Digest, 1)
	job := activate(adopter, local, "2")

	// A new team release replaces the offer, while the adopted assignment
	// keeps the original release and its own threshold.
	updatedMaximum := maximum + 1
	update := blueprintCommand{Name: lesson.Name, Maximum: &updatedMaximum, Change: &blueprintChange{Operation: "customize"}}
	result := applyRelease(t, s, author, update)
	share.Action, share.Expected, share.Review = "review_team_share", result.Digest, ""
	next := command(author, share, 200)
	share.Action, share.Review = "share_team", next.Review
	command(author, share, 200)
	shared = directory(adopter)
	if len(shared.Releases) != 1 || shared.Releases[0].ID != release.ID ||
		shared.Releases[0].Version == release.Version || shared.Releases[0].Maximum != updatedMaximum {
		t.Fatal(shared)
	}
	command(adopter, copyCmd, 409)
	command(author, blueprintCommand{Action: "withdraw_team", TeamShare: &copyIn}, 409)
	current := blueprintTeamAction{ID: release.ID, Version: shared.Releases[0].Version}
	command(author, blueprintCommand{Action: "withdraw_team", TeamShare: &current}, 200)
	if len(directory(adopter).Releases) != 0 {
		t.Fatal("withdrawal left the release in the team catalog")
	}
	command(adopter, copyCmd, 409)
	var rerun blueprintReport
	request(adopter, "POST", "", blueprintCommand{Action: "run", Task: job.Task}, 200, &rerun)
	if rerun.Value != "2" || rerun.Passed || rerun.Task != job.Task {
		t.Fatal(rerun)
	}

	direct := blueprintCommand{Action: "review_team_share", Name: lesson.Name, Expected: result.Digest,
		TeamShare: &blueprintTeamAction{blueprintAudience: blueprintAudience{Recipient: recipient.owner(), Team: "team:checks"}}}
	command(author, direct, 409)
	direct.TeamShare.Team = ""
	direct.Review = command(author, direct, 200).Review
	direct.Action = "share_team"
	command(author, direct, 200)
	outsider = o()
	incoming, outgoing := directory(adopter).Releases, directory(author).Releases
	if len(incoming) != 1 || incoming[0].Audience != blueprintMemberAudience || incoming[0].Outgoing || incoming[0].CanWithdraw ||
		len(outgoing) != 1 || !outgoing[0].Outgoing || !outgoing[0].CanWithdraw ||
		len(directory(outsider).Releases) != 0 || len(directory(foreign).Releases) != 0 {
		t.Fatal(incoming, outgoing)
	}
	directCopy := blueprintCommand{Action: "review_team_copy", TeamShare: &blueprintTeamAction{
		ID: incoming[0].ID, Version: incoming[0].Version, Name: "direct-check",
	}}
	command(outsider, directCopy, 409)
	command(foreign, directCopy, 409)
	command(author, directCopy, 409)
	directCopy.Review = command(adopter, directCopy, 200).Review
	directCopy.Action = "adopt_team"
	if !command(adopter, directCopy, 200).Saved {
		t.Fatal("direct adoption failed")
	}

	// Rejoining grants a different membership and cannot reuse the old copy.
	principal, _, err := s.workspaceMemberships(adopter)
	if err != nil || principal.id == 0 {
		t.Fatal(principal, err)
	}
	_, err = d.setMember(t.Context(), recipient.ID, principal.id, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	rejoined := b()
	if who, _ := artifactUserID(rejoined); who == recipient.owner() {
		t.Fatal("expected a new membership")
	}
	request(rejoined, "POST", "", blueprintCommand{Action: "run", Task: job.Task}, 409, nil)
	command(rejoined, directCopy, 409)
	if len(directory(rejoined).Releases) != 0 {
		t.Fatal("the replacement membership can see the direct share")
	}
	author = a()
	audit, err := s.blueprintTeamHistory(author, "", directCopy.TeamShare.ID, directCopy.TeamShare.Version, "")
	if err != nil || len(audit.Adopters) != 1 || audit.Adopters[0].Member != recipient.owner() || audit.Adopters[0].Active {
		t.Fatal("rejoining transferred attribution", audit, err)
	}
	command(author, blueprintCommand{Action: "withdraw_team", TeamShare: directCopy.TeamShare}, 200)

	account := direct
	account.Action, account.Review = "review_team_share", ""
	account.TeamShare = &blueprintTeamAction{blueprintAudience: blueprintAudience{AccountWide: true}}
	command(author, account, 409)
	grant, err := d.grant(t.Context(), member.owner(), member.account())
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := d.setMember(t.Context(), member.ID, grant.principal.id, "admin", 0); err != nil || !ok {
		t.Fatal(ok, err)
	}
	author, outsider = a(), o()
	if !directory(author).CanPublishAccount || directory(outsider).CanPublishAccount {
		t.Fatal("account publishing rights were incorrect")
	}
	account.Review = command(author, account, 200).Review
	account.Action = "share_team"
	command(author, account, 200)
	incoming = directory(outsider).Releases
	if len(incoming) != 1 || incoming[0].Audience != blueprintAccountAudience || incoming[0].CanWithdraw || len(directory(foreign).Releases) != 0 {
		t.Fatal(incoming)
	}
	accountCopy := blueprintCommand{Action: "review_team_copy", TeamShare: &blueprintTeamAction{
		ID: incoming[0].ID, Version: incoming[0].Version,
	}}
	command(foreign, accountCopy, 409)
	command(outsider, blueprintCommand{Action: "withdraw_team", TeamShare: accountCopy.TeamShare}, 409)
	accountCopy.Review = command(outsider, accountCopy, 200).Review
	accountCopy.Action = "adopt_team"
	command(outsider, accountCopy, 200)
	command(author, blueprintCommand{Action: "withdraw_team", TeamShare: accountCopy.TeamShare}, 200)
	if len(directory(outsider).Releases) != 0 {
		t.Fatal("withdrawal left the account release in the catalog")
	}
}
