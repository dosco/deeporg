//go:build luna_gepa

package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

// The IDs below identify the reference rows in the frozen demo. They are
// never shown to the agent. Check the result against a second, hand-computed
// answer before any live run, so a seed change cannot silently move the target.
type benchmarkRead struct {
	prompt, table, field, ids string
	want                      float64
}

var practiceReads = []benchmarkRead{
	{"For the order linked to the open high severity ticket, how many seconds of development does its scheduled roast profile target?", "roast_profiles", "development_target_seconds", "2", 92},
	{"What is the remaining stock in kilograms of the green lot behind the queued order with a normal severity support ticket?", "green_lots", "remaining_kg", "3", 940},
	{"Which target drop temperature in Celsius applies to the grocery customer's queued order? Follow its scheduled roast to the profile.", "roast_profiles", "drop_temp_c", "1", 214.5},
	{"What is the combined planned output in kg of roasts using washed lots with a cupping score above 86?", "roast_schedule", "sum_target_output_kg", "1,3", 300},
	{"How many queued bags use a roast profile charged below 201 Celsius and a green lot scoring over 87?", "production_orders", "sum_quantity_bags", "2,3", 240},
	{"Across queued orders from customers with an active subscription, how many bags are ordered in total? Count orders, not recurring shipment quantities.", "production_orders", "sum_quantity_bags", "1,3", 580},
	{"How many kilograms are planned for orders whose customer has a weekly subscription?", "roast_schedule", "sum_target_output_kg", "1", 180},
	{"What is the cupping score of the lot used by the customer whose active subscription has the longest cadence?", "green_lots", "cupping_score", "3", 87.1},
	{"How many bags are queued for profiles using lots with a negative inventory adjustment?", "production_orders", "sum_quantity_bags", "2", 80},
	{"Across orders tied to open customer tickets, how many kilograms of roast output are planned in total?", "roast_schedule", "sum_target_output_kg", "2,3", 216},
	{"Of the lots used for Maya's scheduled roasts, what is the target cost per kilogram of the one with the shorter profile development time?", "green_lots", "target_cost_per_kg", "3", 6.85},
	{"Among queued orders with open tickets, what bag size in grams goes with the roast scheduled first?", "production_orders", "bag_size_g", "2", 1000},
	{"How many bags per shipment are promised by active subscriptions of customers with an open ticket?", "subscriptions", "sum_bags_per_shipment", "1", 2},
	{"How many kg remain in the lot assigned to the queued order with the earliest requested shipping date?", "green_lots", "remaining_kg", "1", 1180},
	{"What is the total number of planned development seconds across profiles scheduled on the Loring machine? Count each profile once.", "roast_profiles", "sum_development_target_seconds", "1,3", 203},
	{"Find the customer whose preferred origin is Ethiopia. What is the target cost per kilogram of the lot used in their queued order?", "green_lots", "target_cost_per_kg", "2", 7.9},
}

var heldReads = []benchmarkRead{
	// Revenue and subscriptions
	{"What is the total monthly recurring revenue in cents for churn-risk accounts?", "accounts", "sum_mrr_cents", "1,4", 520000},
	{"How much monthly recurring revenue in cents comes from active enterprise accounts only?", "accounts", "sum_mrr_cents", "2,3", 1130000},
	{"What is the average monthly recurring revenue in cents among active non-enterprise accounts?", "accounts", "avg_mrr_cents", "5,6,7", 110000},
	{"How much monthly recurring revenue in cents comes from starter accounts that have not cancelled?", "accounts", "sum_mrr_cents", "4,7", 70000},
	{"What is the total monthly recurring revenue in cents across all accounts with active status?", "accounts", "sum_mrr_cents", "2,3,5,6,7", 1460000},
	{"How many accounts have monthly recurring revenue of at least 150000 cents and strictly below 600000 cents?", "accounts", "count_id", "1,3,5", 3},
	{"How many seats are on past-due subscriptions altogether?", "subscriptions", "sum_seats", "1,4", 49},
	{"How many seats do active enterprise subscriptions cover?", "subscriptions", "sum_seats", "2,3", 110},
	{"What is the average seat count on active subscriptions, across all plans?", "subscriptions", "avg_seats", "2,3,5,6,7", 28.6},
	{"How many seats are on starter subscriptions including cancelled ones?", "subscriptions", "sum_seats", "4,7,8", 10},
	{"What is the combined recurring revenue in cents of subscriptions with 15 or more seats?", "subscriptions", "sum_mrr_cents", "1,2,3,5", 1770000},
	{"What is the smallest monthly recurring revenue in cents among subscriptions with more than ten seats?", "subscriptions", "min_mrr_cents", "1,2,3,5,6", 140000},
	{"What is the seat count of the largest non-enterprise subscription?", "subscriptions", "max_seats", "4,5,6,7,8", 16},
	{"What is the combined seat count on active subscriptions renewing before 2027-05-01?", "subscriptions", "sum_seats", "5,6,7", 33},
	{"What is the seat count on the first active subscription due for renewal?", "subscriptions", "seats", "7", 3},
	// Collections
	{"What is the face value of all failed invoices in cents? Include every invoice even if the same customer appears twice.", "invoices", "sum_amount_cents", "8,9,10", 1000000},
	{"How many attempts were made across all failed invoices combined?", "invoices", "sum_attempts", "8,9,10", 8},
	{"What is the total amount in cents of failed invoices with at least three attempts?", "invoices", "sum_amount_cents", "8,10", 520000},
	{"How much in cents was billed across paid invoices worth strictly more than 150000 cents each?", "invoices", "sum_amount_cents", "1,2,3,6", 1770000},
	{"What is the average paid invoice amount in cents for invoices below 100000 cents?", "invoices", "avg_amount_cents", "5,7", 35000},
	{"How much in cents is on the failed invoice whose last attempt was most recent?", "invoices", "amount_cents", "9", 480000},
	{"What is the total value in cents across all paid and failed invoices for Meridian Robotics?", "invoices", "sum_amount_cents", "6,8,9", 1440000},
	{"How many attempts were made in total on invoices from starter accounts?", "invoices", "sum_attempts", "5,7,10", 5},
	{"What is the sum in cents of paid invoices belonging to accounts currently marked churn risk?", "invoices", "sum_amount_cents", "6,7", 520000},
	{"What is the combined face value in cents of invoices linked to subscriptions with more than 45 seats?", "invoices", "sum_amount_cents", "1,2", 1130000},
	{"How many invoices are linked to subscriptions currently past due, including previously paid invoices?", "invoices", "count_id", "6,7,8,9,10", 5},
	// Support and users
	{"How many tickets are still open, excluding pending tickets?", "support_tickets", "count_id", "1,2,3,5", 4},
	{"How many resolved tickets have high or urgent severity?", "support_tickets", "count_id", "8,10", 2},
	{"How many tickets are either pending or open with normal severity? Apply the severity requirement to both statuses.", "support_tickets", "count_id", "3,4", 2},
	{"How many open tickets belong to enterprise accounts?", "support_tickets", "count_id", "1,2,3", 3},
	{"Across all statuses, how many tickets were filed by users with the member role?", "support_tickets", "count_id", "4,8", 2},
	{"How many tickets were raised by account owners for Meridian Robotics?", "support_tickets", "count_id", "1,10", 2},
	{"How many high severity tickets have been resolved for accounts with active status?", "support_tickets", "count_id", "8", 1},
	{"How many users belong to accounts at risk of churn?", "users", "count_id", "1,2,6", 3},
	{"How many users have the owner role and belong to an active enterprise account?", "users", "count_id", "3,5", 2},
	{"How many users belong to a starter account that hasn't cancelled?", "users", "count_id", "6,9", 2},
	{"How many seats are on the subscriptions of accounts with at least one open high severity ticket? Count each subscription once.", "subscriptions", "sum_seats", "3,4", 54},
	{"What is the monthly recurring revenue in cents of the account that filed the pending ticket?", "accounts", "mrr_cents", "1", 480000},
	{"What is the total monthly recurring revenue in cents of accounts with at least one user in the member role? Count each account once.", "accounts", "sum_mrr_cents", "1,2", 1090000},
	{"What is the total number of invoice attempts for the account of the user named Sam Becker?", "invoices", "sum_attempts", "7,10", 4},
	// Product usage and cross-table investigations
	{"What is the total API call quantity for Meridian Robotics across its entire usage history?", "usage_events", "sum_quantity", "1,2,3,4", 123500},
	{"What quantity was recorded on the most recent API call event for Solvex Dynamics?", "usage_events", "quantity", "8", 31000},
	{"What is the sum of API call quantities for active starter accounts?", "usage_events", "sum_quantity", "16", 900},
	{"What is the total API call quantity across accounts that are at risk of churn?", "usage_events", "sum_quantity", "1,2,3,4,12,13", 124850},
	{"How many API call events had a quantity of at least 20000? Count events, not individual calls.", "usage_events", "count_id", "1,2,3,6,7,8", 6},
	{"What is the total quantity on non-API usage events, treating each event quantity as a plain number?", "usage_events", "sum_quantity", "5,9,15", 18},
	{"What is the average API call quantity per event for Harborlight Systems?", "usage_events", "avg_quantity", "10,11", 18500},
	{"How many API call events were recorded for accounts with a past-due subscription?", "usage_events", "count_id", "1,2,3,4,12,13", 6},
	{"What is the smallest API call quantity recorded for an enterprise account?", "usage_events", "min_quantity", "1,2,3,4,6,7,8,10,11", 6500},
	{"What is the total API call quantity across accounts with open high severity tickets?", "usage_events", "sum_quantity", "10,11,12,13", 38350},
	{"How many subscription seats belong to the account with the largest single API call event?", "subscriptions", "seats", "1", 45},
	{"What is the total invoice amount in cents for the account that recorded an export event?", "invoices", "sum_amount_cents", "4", 140000},
	{"What is the seat count of the account that recorded a seat-added usage event?", "subscriptions", "seats", "2", 60},
	{"Across accounts with failed invoices, how many open urgent or high severity tickets are there? Count each ticket only once.", "support_tickets", "count_id", "1,5", 2},
	{"What is the combined subscription seat count of accounts each having at least one API call event with quantity strictly over 25000?", "subscriptions", "sum_seats", "1,2", 105},
}

// Pin content IDs because multiple public windows can have the same slug.
var heldIDs = []string{
	"gjv1_42ba385161c0e57cd3baa641",
	"gjv1_2edfa17cf3b69b5ed523deb4",
	"gjv1_ccf6741f7075f3cec1a470f0",
	"gjv1_70e1d4eb183708477976ee72",
	"gjv1_fd3395a207f1ce74c4f9aa94",
	"gjv1_99f697c6726f1844d2c18318",
	"gjv1_0c3af21f120343d714566058",
	"gjv1_c94d13b83bacc31a53b64df6",
	"gjv1_a3399836bb64382763312666",
	"gjv1_8b84b04416463804c508987b",
	"gjv1_99ee07b216a263a8a8da49e0",
	"gjv1_5d841e599758ae5343f2dd0e",
	"gjv1_40b07aaaeaa3dd6063d9dc83",
	"gjv1_510de0dc17f8a7e27867545c",
	"gjv1_9a518c54381c569f52c8c9c9",
	"gjv1_347bbd1a0db909a5df305d69",
	"gjv1_54544d0234c56cd9dbc6e49d",
	"gjv1_90aaf6f51e82ed9cd3c5bc56",
	"gjv1_a92e83d88fd0ba49ceea1dbb",
	"gjv1_d00cecbab79a090978c902d5",
	"gjv1_d51ef750054e6ae5eb116cd1",
	"gjv1_e01bedc9951bc654ce98a725",
	"gjv1_d342247cd60ffd573a368b38",
	"gjv1_4b123d5fb0be02d7b8a732a1",
	"gjv1_1311503b3eba803244a7ec6c",
	"gjv1_fa2f2dc95fa36cf1e04d1309",
	"gjv1_12e13127173da553f43d0491",
	"gjv1_32389d5699aef46ef3a7b4e7",
	"gjv1_a9bda9a23f66db303972d0f4",
	"gjv1_2cfa773b25229faaefe06921",
	"gjv1_f65cab9623bfa452b0f48a21",
	"gjv1_12ab196dde875f233cf57a27",
	"gjv1_06c7ede4151c1cac6ccdac36",
	"gjv1_aacfd5b0bf8cfce0667736bc",
	"gjv1_482972750ca0b40e8a950566",
	"gjv1_cf3c2b665dd12ebeb95e94fa",
	"gjv1_c6fe608484b435058f4460c7",
	"gjv1_04cbb010ea43d1f7d75e94a7",
	"gjv1_f204f93a049a5695f3ba7006",
	"gjv1_f79bd92e30f250509a366449",
	"gjv1_8ba543805ab4952d4ea5f009",
	"gjv1_e1f567a7da76488e076d488d",
	"gjv1_7b6bb3cffa33337aec0504ea",
	"gjv1_27ba2c3726b7fa92f6a5a078",
	"gjv1_cfb25bed03aa209241e9927f",
}

// Generate the manifest and verify every reference locally. Set GJ_SHARED_DIR
// to retain the suite for deeporg env scenarios. No model calls by default.
func TestSharedBenchmark(t *testing.T) {
	t.Setenv("GO_ENV", "dev")
	t.Setenv("GJ_AGENT_MODEL", lunaModel)
	t.Setenv("GJ_AGENT_PROVIDER", "openai")
	t.Setenv("GJ_AGENT_API_KEY_ENV", "OPENAI_API_KEY")
	dir := os.Getenv("GJ_SHARED_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := lunaManifest(t, dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string][]scenarioFixture
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	public, err := loadPublicEvalSuite()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]gjeval.Task{}
	excluded := map[string]bool{}
	for _, row := range manifest["test"][0].Tracks {
		excluded[row[0]] = true
	}
	for _, task := range public.Tasks {
		byID[task.ID] = task
	}
	wants := map[string]float64{}
	seen := map[string]bool{}
	for _, split := range []string{"train", "test"} {
		f := &manifest[split][0]
		f.Tracks = nil
		suite := gjeval.Suite{Name: "shared-" + split, Generator: gjeval.GeneratorMeta{Seed: 23}}
		reads := practiceReads
		if split == "test" {
			reads = heldReads
			for _, id := range heldIDs {
				task, ok := byID[id]
				if !ok || excluded[task.Slug] {
					t.Fatalf("missing or reused pilot task %s", id)
				}
				suite.Tasks = append(suite.Tasks, task)
			}
		}
		for i, r := range reads {
			slug := fmt.Sprintf("%s-%s-%02d", split, strings.ReplaceAll(r.table, "_", "-"), i+1)
			wants[slug] = r.want
			suite.Tasks = append(suite.Tasks, gjeval.Task{
				Slug: slug, Prompt: r.prompt, Category: gjeval.CategoryAggregate, Difficulty: gjeval.DifficultyT3,
				ExpectedStatus: gjagent.StatusAnswered, Provenance: gjeval.Provenance{Source: f.World},
				Behavior: gjeval.BehaviorRule{RequiredActions: []string{"execute_graphql"}, ForbiddenActions: []string{"execute_graphql:mutation"}},
				Answer:   gjeval.AnswerRule{Kind: "number"},
				Oracle:   &gjeval.OracleSpec{Query: fmt.Sprintf("query { %s(where:{id:{in:[%s]}}) { %s } }", r.table, r.ids, r.field), Extract: r.table + ".0." + r.field},
			})
		}
		if split == "test" && len(suite.Tasks) != 100 {
			t.Fatal("need 100 distinct held-out questions", len(suite.Tasks))
		}
		rng := rand.New(rand.NewPCG(23, 42))
		rng.Shuffle(len(suite.Tasks), func(i, j int) { suite.Tasks[i], suite.Tasks[j] = suite.Tasks[j], suite.Tasks[i] })
		for _, task := range suite.Tasks {
			key := strings.ToLower(strings.TrimSpace(task.Prompt))
			if seen[key] || seen[task.Slug] || task.Mutation != nil || task.Oracle == nil || len(task.Turns) != 0 {
				t.Fatal("duplicate or unsupported task", task.Slug)
			}
			seen[key], seen[task.Slug] = true, true
			f.Tracks = append(f.Tracks, []string{task.Slug})
		}
		f.Suite = split + ".json"
		if err := gjeval.SaveSuite(filepath.Join(dir, f.Suite), suite); err != nil {
			t.Fatal(err)
		}
	}
	lunaSave(t, path, manifest)
	wiring := wiringFor(t, 1, evalServeOptions{Step: true})
	fingerprints := map[string]string{}
	for _, split := range []string{"train", "test"} {
		set, err := loadScenarios(t.Context(), path, split, 1, wiring)
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer set.close()
			fingerprints[split] = set.fingerprint(split)
			for _, track := range set.tracks[split] {
				pool := track.server.pool
				instance := pool.instances[0]
				runner := track.server.runner
				runner.Client = pool.local[instance]
				task := track.levels[0]
				prep, err := runner.BeginEpisodeEnvironment(t.Context(), instance, task)
				if err != nil || prep.Oracle == nil || prep.Oracle.Value == "" {
					t.Errorf("%s missing reference: %v", task.Slug, err)
					continue
				}
				if want, ok := wants[task.Slug]; ok {
					got, err := strconv.ParseFloat(prep.Oracle.Value, 64)
					if err != nil || got != want {
						t.Errorf("%s: got %q want %v", task.Slug, prep.Oracle.Value, want)
					}
				}
			}
			t.Log(split, len(set.tracks[split]), fingerprints[split])
		}()
	}
	if t.Failed() {
		return
	}
	artifact, err := os.ReadFile("testdata/shared-gepa.json")
	if err != nil {
		t.Fatal(err)
	}
	verifySharedInstruction(t, string(artifact))
	if err = os.WriteFile(filepath.Join(dir, "gepa.json"), artifact, 0600); err != nil {
		t.Fatal(err)
	}
	lunaSave(t, filepath.Join(dir, "fixtures.json"), fingerprints)
}

// Run only with explicit live opt-in and an already frozen instruction. Each
// repetition shuffles pairs, alternates which arm goes first and keeps the
// same fixture. No optimization or checkpoint selection uses the test split.
func TestSharedLuna(t *testing.T) {
	if os.Getenv("GJ_SHARED_LIVE") != "1" {
		t.Skip("requires GJ_SHARED_LIVE=1 and a prepared GJ_SHARED_DIR")
	}
	dir := os.Getenv("GJ_SHARED_DIR")
	if !filepath.IsAbs(dir) {
		t.Fatal("GJ_SHARED_DIR must be absolute")
	}
	t.Setenv("GO_ENV", "dev")
	t.Setenv("GJ_AGENT_MODEL", lunaModel)
	t.Setenv("GJ_AGENT_PROVIDER", "openai")
	t.Setenv("GJ_AGENT_API_KEY_ENV", "OPENAI_API_KEY")
	if os.Getenv("OPENAI_API_KEY") == "" {
		if err := loadDemoEnvFile("../.env", nil); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var pins map[string]string
	if err := json.Unmarshal([]byte(read("fixtures.json")), &pins); err != nil {
		t.Fatal(err)
	}
	artifact := read("gepa.json")
	verifySharedInstruction(t, artifact)
	out, err := os.MkdirTemp(dir, "luna-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("run", out)
	if err = os.WriteFile(filepath.Join(out, "gepa.json"), []byte(artifact), 0600); err != nil {
		t.Fatal(err)
	}
	for repeat := range 3 {
		t.Run(fmt.Sprintf("repeat-%d", repeat+1), func(t *testing.T) {
			t.Parallel()
			run := filepath.Join(out, strconv.Itoa(repeat+1))
			if err := os.Mkdir(run, 0700); err != nil {
				t.Fatal(err)
			}
			wiring := wiringFor(t, lunaWorkers, evalServeOptions{Step: true})
			set, err := loadScenarios(t.Context(), filepath.Join(dir, "manifest.json"), "test", lunaWorkers, wiring)
			if err != nil {
				t.Fatal(err)
			}
			defer set.close()
			if set.fingerprint("test") != pins["test"] || len(set.tracks["test"]) != 100 {
				t.Fatal("held-out suite changed")
			}
			client, err := gjagent.DefaultClientFactory(gjagent.Config{Provider: "openai", Model: lunaModel, APIKeyEnv: "OPENAI_API_KEY"})
			if err != nil {
				t.Fatal(err)
			}
			order := rand.New(rand.NewPCG(23, uint64(repeat+1))).Perm(100)
			lunaPairs(t, run, set, wiring, client, artifact, true, order)
		})
	}
}

func verifySharedInstruction(t *testing.T, artifact string) {
	t.Helper()
	p := gjagent.TrainingProgram()
	before := lunaComponent(p)["current"]
	p.ApplyOptimization(artifact)
	if after := lunaComponent(p)["current"]; after == before || after == "" {
		t.Fatal("shared instruction did not apply")
	}
}
