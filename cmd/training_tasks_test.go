package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

// Extra training tasks for the public suite's world, kept out of the public
// suite itself so the benchmark does not move.
//
// The public suite has four watch-delivery tasks (read a watch's unseen event,
// say what changed, mark it seen). A held-out split that keeps three of them
// for measurement leaves one to train on, and a trained model then answers the
// three correctly but skips the catalog lookup of gj_watch_event, which the
// engine requires. These tasks are more of that kind, on tables and events the
// public delivery tasks do not use, with their own wording.
//
// Serve them beside the public suite:
//
//	deeporg env serve --suite public,training/tasks/watch-delivery.json --split <file> --side train
//
// A task id missing from the split's train list is served on the eval side, so
// list these ids under train.
//
// The file is generated from trainingDeliverySpecs; regenerate it with
// GJ_UPDATE_TRAINING_TASKS=1 go test ./cmd -run TestTrainingWatchDeliveryTasks.
const trainingDeliveryTasksPath = "../training/tasks/watch-delivery.json"

// The generator contract these tasks were written under. Pinned so a later
// generator bump does not silently change every id in the file.
const trainingDeliveryGeneratorVersion = "graphjin.eval.generator/v24"

type trainingDeliverySpec struct {
	slug, watch, table, fields string
	where                      [2]string // column, value; empty for every row
	trigger                    string    // a write after the watch exists, for a watch with nothing to report yet
	prompt                     string
}

var trainingDeliverySpecs = []trainingDeliverySpec{
	{slug: "users", watch: "training_users", table: "users", fields: "id name role",
		prompt: "Review the unseen event from the users watch, report what changed, and mark that event seen after review."},
	{slug: "subscriptions", watch: "training_subscriptions", table: "subscriptions", fields: "id plan status",
		prompt: "The subscriptions watch has an event nobody has looked at yet. Tell me what changed, then mark the event as seen."},
	{slug: "usage-events", watch: "training_usage_events", table: "usage_events", fields: "id kind quantity",
		prompt: "Check the unseen event raised by the usage events watch, summarize what it reports, and mark it seen."},
	{slug: "new-payments", watch: "training_new_payments", table: "payments", fields: "id reference amount_cents",
		trigger: `mutation { payments(insert: {id: 990021, invoice_id: 2, amount_cents: 25000, reference: "TRAIN-WATCH-021", recorded_at: "2027-01-20T09:30:00Z"}) { id } }`,
		prompt:  "A payment came in and tripped the new-payments watch. Read the unseen event, say which payment it was, and mark the event seen."},
	{slug: "past-due-subscriptions", watch: "training_past_due_subscriptions", table: "subscriptions", fields: "id account_id plan status",
		where:  [2]string{"status", "past_due"},
		prompt: "Go through the unseen event from the past-due subscriptions watch. What does it say changed? Mark it seen when you are done."},
	{slug: "account-owners", watch: "training_account_owners", table: "users", fields: "id name email role",
		where:  [2]string{"role", "owner"},
		prompt: "Our account-owners watch fired. Read the event that is still unseen, report the change, and mark it seen."},
	{slug: "api-usage", watch: "training_api_usage", table: "usage_events", fields: "id account_id kind quantity",
		where:  [2]string{"kind", "api_call"},
		prompt: "An unseen alert is waiting from the API usage watch. Explain what it reports and acknowledge it by marking it seen."},
	{slug: "admin-users", watch: "training_admin_users", table: "users", fields: "id name email role",
		where:   [2]string{"role", "admin"},
		trigger: `mutation { users(insert: {id: 990031, account_id: 2, name: "Priya Natarajan", email: "priya.natarajan@example.com", role: "admin", last_login_at: "2027-01-18T08:00:00Z"}) { id } }`,
		prompt:  "Someone was just given admin rights and the admin-users watch caught it. Review that unseen event, tell me who it was, and mark it seen."},
}

func buildTrainingDeliverySuite(t *testing.T) gjeval.Suite {
	t.Helper()
	public, err := loadPublicEvalSuite()
	if err != nil {
		t.Fatal(err)
	}
	// Borrow the role, budget and collateral of the public delivery task the
	// split trains on, so these differ from it only in what they ask.
	var model *gjeval.Task
	for index := range public.Tasks {
		if public.Tasks[index].Slug == "reactive-delivery-payments" {
			model = &public.Tasks[index]
		}
	}
	if model == nil || model.Mutation == nil {
		t.Fatal("the public suite has no reactive-delivery-payments task to model these on")
	}
	ready := gjeval.OracleSpec{
		Query:   `query { gj_watch_event(where: {seen: {eq: false}}, order_by: {created_at: desc}, limit: 1) { seen } }`,
		Extract: "gj_watch_event.0.seen", AllowMissing: true,
	}
	post := ready
	post.Query = `query { gj_watch_event(order_by: {created_at: desc}, limit: 1) { seen } }`

	suite := gjeval.Suite{
		Name:               "DeepORG training tasks: watch delivery",
		Description:        "Watch-delivery tasks for training on the public suite's world. Not part of the public benchmark.",
		CatalogFingerprint: public.CatalogFingerprint,
		Generator:          gjeval.GeneratorMeta{Version: public.Generator.Version, Seed: public.Generator.Seed},
	}
	for _, spec := range trainingDeliverySpecs {
		args := "first: 25, after: $cursor"
		if spec.where[0] != "" {
			args = fmt.Sprintf("where: {%s: {eq: %q}}, %s", spec.where[0], spec.where[1], args)
		}
		subscription := fmt.Sprintf("subscription %s { %s(%s) { %s } %s_cursor }",
			spec.watch, spec.table, args, spec.fields, spec.table)
		setup := []gjeval.GraphQLStep{{
			Query: fmt.Sprintf(`mutation { gj_watch(insert: {name: %q, description: "DeepORG training watch", query: %q}) { id name enabled } }`,
				spec.watch, subscription),
			WaitAfterMS: 1200,
		}}
		if spec.trigger != "" {
			setup = append(setup, gjeval.GraphQLStep{Query: spec.trigger, WaitAfterMS: 1200})
		}
		readyCopy, postCopy := ready, post
		suite.Tasks = append(suite.Tasks, gjeval.Task{
			Category: gjeval.CategoryReactive, Difficulty: gjeval.DifficultyT4,
			Slug:   "reactive-delivery-" + spec.slug,
			Prompt: spec.prompt,
			Provenance: gjeval.Provenance{
				GeneratorVersion: trainingDeliveryGeneratorVersion, Source: "training-watch-delivery",
				Seed: public.Generator.Seed, SourceID: spec.watch,
			},
			CapabilityProfile: model.CapabilityProfile, ExpectedStatus: gjagent.StatusAnswered,
			Budget:   model.Budget,
			Method:   gjeval.MethodRule{RequireQueryMatch: []string{`(?s)mutation.*gj_watch_event.*update.*seen\s*:\s*true`}},
			Behavior: gjeval.BehaviorRule{RequiredActions: []string{"query_catalog", "execute_graphql", "execute_graphql:mutation"}},
			Mutation: &gjeval.MutationSpec{
				ResetStrategy: "sqlite-copy",
				Setup:         setup,
				ReadyState:    &readyCopy, ReadyValue: "false", ReadyTimeoutMS: 10000,
				PostState: postCopy, ExpectedValue: "true",
				Collateral: append([]gjeval.OracleSpec(nil), model.Mutation.Collateral...),
			},
		})
	}
	if err := suite.Normalize(); err != nil {
		t.Fatal(err)
	}
	return suite
}

func TestTrainingWatchDeliveryTasks(t *testing.T) {
	want, err := gjeval.MarshalSuite(buildTrainingDeliverySuite(t))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("GJ_UPDATE_TRAINING_TASKS") == "1" {
		if err := os.MkdirAll(filepath.Dir(trainingDeliveryTasksPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(trainingDeliveryTasksPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(trainingDeliveryTasksPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, want) {
		t.Fatalf("%s is not what trainingDeliverySpecs generate; regenerate it with GJ_UPDATE_TRAINING_TASKS=1", trainingDeliveryTasksPath)
	}

	merged, source, err := resolveEnvSuite("public," + trainingDeliveryTasksPath)
	if err != nil {
		t.Fatal(err)
	}
	public, err := loadPublicEvalSuite()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged.Tasks) != len(public.Tasks)+len(trainingDeliverySpecs) || !strings.HasPrefix(source, "public+") {
		t.Fatalf("merged %d tasks from %q", len(merged.Tasks), source)
	}
	// Training on a measured prompt would make the measurement meaningless.
	prompts := make(map[string]string, len(public.Tasks))
	for _, task := range public.Tasks {
		prompts[strings.ToLower(task.Prompt)] = task.Slug
	}
	slugs := make(map[string]bool, len(public.Tasks))
	for _, task := range public.Tasks {
		slugs[task.Slug] = true
	}
	for _, spec := range trainingDeliverySpecs {
		if slug, ok := prompts[strings.ToLower(spec.prompt)]; ok {
			t.Errorf("training task %s repeats the public task %s's prompt", spec.slug, slug)
		}
		if slugs["reactive-delivery-"+spec.slug] {
			t.Errorf("training task %s reuses a public slug", spec.slug)
		}
		for _, held := range []string{"invoices", "support_tickets", "accounts"} {
			if spec.table == held {
				t.Errorf("training task %s watches %s, which a public delivery task watches", spec.slug, held)
			}
		}
	}
}

func TestResolveEnvSuiteListRefusesATaskServedTwice(t *testing.T) {
	if _, _, err := resolveEnvSuite("public,public"); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("the same suite twice must be refused as duplicates: %v", err)
	}
	if _, _, err := resolveEnvSuite("public,"); err == nil {
		t.Fatal("an empty list entry must be refused")
	}
}
