//go:build luna_gepa

package main

// Opt-in experiment. GJ_LUNA_LIVE=1 go test -tags luna_gepa -timeout 3h -count=1 -v ./cmd -run '^TestLunaGEPA$'
// Without GJ_LUNA_LIVE, check the reference queries against isolated demo databases.
import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
)

const lunaModel = "gpt-6-luna"
const lunaExecutor = "task.root::instruction"
const lunaWorkers = 4

// Ax 25.6.19 also exposes the legacy root::instruction alias. Proposing
// changes to the alias alongside an unchanged canonical value is a no-op.
func lunaComponent(program *ax.AxAgent) map[string]any {
	for _, raw := range program.GetOptimizableComponents().(*ax.AxArray).Items {
		component := raw.(map[string]any)
		if component["id"] == lunaExecutor {
			return component
		}
	}
	panic("missing Ax executor instruction")
}

type lunaReflection struct{ ax.AIClient }

func (c lunaReflection) Chat(ctx context.Context, req, opts map[string]any) (any, error) {
	// The Go optimizer supplies the examples as JSON. Ask for a usable
	// replacement instruction instead of a retrospective about the examples.
	prompt := req["chatPrompt"].([]any)
	system := ax.Object("role", "system", "content", "You are optimizing an agent's executor. Based on the supplied training examples, predictions and scores, write one concise reusable instruction for the agent to improve on future questions across different businesses. Output only the replacement instruction. Do not include scores, example-specific facts, names, answers, or commentary.")
	req["chatPrompt"] = append(ax.Array(system), prompt...)
	return c.AIClient.Chat(ctx, req, opts)
}

type lunaEngine struct {
	t        *testing.T
	dir      string
	client   ax.AIClient
	proposal map[string]any
	ax.OptimizerEvaluator
}

func (g *lunaEngine) Optimize(req map[string]any, ev ax.OptimizerEvaluator) (any, error) {
	req["components"] = ax.Array(lunaComponent(gjagent.TrainingProgram()))
	g.OptimizerEvaluator = ev
	return ax.NewGEPA(lunaReflection{g.client}, nil).Optimize(req, g)
}

func (g *lunaEngine) Evaluate(candidate, opts map[string]any) (any, error) {
	phase := opts["phase"]
	if phase == "child minibatch" {
		p := gjagent.TrainingProgram()
		before := lunaComponent(p)["current"]
		p.ApplyOptimizedComponents(candidate)
		if after := lunaComponent(p)["current"]; after == before || after != candidate[lunaExecutor] {
			return nil, fmt.Errorf("GEPA proposal did not change the executor instruction")
		}
		lunaSave(g.t, filepath.Join(g.dir, "proposal.json"), candidate)
		g.proposal = candidate
	}
	out, err := g.OptimizerEvaluator.Evaluate(candidate, opts)
	if err == nil {
		stats := out.(map[string]any)
		lunaSave(g.t, filepath.Join(g.dir, fmt.Sprintf("phase-%s.json", phase)), map[string]any{
			"mean_reward": stats["avg"], "count": stats["count"], "sum": stats["sum"],
		})
		g.t.Logf("%s mean reward %.4f (%v questions)", phase, stats["avg"], stats["count"])
	}
	return out, err
}

func lunaSave(t *testing.T, path string, data any) {
	t.Helper()
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func lunaManifest(t *testing.T, dir string) string {
	t.Helper()
	manifest := map[string][]scenarioFixture{}
	add := func(split, project string, tasks []gjeval.Task) {
		path, err := filepath.Abs("../examples/" + project)
		if err != nil {
			t.Fatal(err)
		}
		suite := "public"
		if split != "test" {
			// The two development suites use only their primary transactional database.
			// Seed independent SQLite copies without starting vendor containers.
			db := map[string]string{"train": "ops", "validation": "mes"}[split]
			local, err := filepath.Abs(filepath.Join(dir, project))
			if err != nil {
				t.Fatal(err)
			}
			seed := "seed/" + db + ".json"
			if err := copyEvalFile(filepath.Join(path, seed), filepath.Join(local, seed)); err != nil {
				t.Fatal(err)
			}
			ddl := "schema-ddl/" + db + ".ddl"
			content, err := os.ReadFile(filepath.Join(path, ddl))
			if err != nil {
				t.Fatal(err)
			}
			// The source uses PostgreSQL's now() as a timestamp default.
			content = bytes.ReplaceAll(content, []byte("now()"), []byte("CURRENT_TIMESTAMP"))
			if err := os.MkdirAll(filepath.Join(local, "schema-ddl"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(local, ddl), content, 0600); err != nil {
				t.Fatal(err)
			}
			config := fmt.Sprintf(`app_name: %s
mode: dev
roles: [{name: fab_planner}]
auth: {type: none, development: true}
sources:
  - name: %s
    kind: database
    type: sqlite
    default: true
    access: {read: public, write: authenticated, delete: blocked, missing_namespace_column: allow}
`, project, db)
			if err := os.WriteFile(filepath.Join(local, "dev.yml"), []byte(config), 0600); err != nil {
				t.Fatal(err)
			}
			path = local
			suite = split + ".json"
			s := gjeval.Suite{Name: project, Generator: gjeval.GeneratorMeta{Seed: 23}, Tasks: tasks}
			if err := gjeval.SaveSuite(filepath.Join(dir, suite), s); err != nil {
				t.Fatal(err)
			}
		}
		f := scenarioFixture{Project: path, Organization: project, World: project, Suite: suite, Freeze: "2027-01-15T12:00:00Z"}
		for _, task := range tasks {
			if task.Oracle == nil || task.Mutation != nil || len(task.Turns) > 0 {
				t.Fatal("expected a single read with a database answer", task.Slug)
			}
			f.Tracks = append(f.Tracks, []string{task.Slug})
		}
		manifest[split] = []scenarioFixture{f}
	}
	question := func(source, slug, prompt, table, filter, field string) gjeval.Task {
		return gjeval.Task{Slug: slug, Prompt: prompt, Category: gjeval.CategoryAggregate, Difficulty: gjeval.DifficultyT2,
			ExpectedStatus: gjagent.StatusAnswered, Provenance: gjeval.Provenance{Source: source},
			Behavior: gjeval.BehaviorRule{RequiredActions: []string{"execute_graphql"}},
			Method:   gjeval.MethodRule{RequireQueryMatch: []string{"(?i)" + field}},
			Answer:   gjeval.AnswerRule{Kind: "number"},
			Oracle:   &gjeval.OracleSpec{Query: fmt.Sprintf("query { %s%s { %s } }", table, filter, field), Extract: table + ".0." + field}}
	}
	add("train", "coffee-roastery", []gjeval.Task{
		question("coffee", "washed", "How many kilos of washed green coffee do we have left?", "green_lots", "(where:{process:{eq:\"washed\"}})", "sum_remaining_kg"),
		question("coffee", "bags", "How many bags in our production queue are in packs smaller than a kilo?", "production_orders", "(where:{status:{eq:\"queued\"},bag_size_g:{lt:1000}})", "sum_quantity_bags"),
		question("coffee", "maya", "How many kilograms is Maya scheduled to roast in total?", "roast_schedule", "(where:{operator:{eq:\"Maya\"}})", "sum_target_output_kg"),
		question("coffee", "quality", "What is the highest cupping score among lots with over 900 kg remaining?", "green_lots", "(where:{remaining_kg:{gt:900}})", "max_cupping_score"),
		question("coffee", "delivery", "How many bags do we need for one shipment to every active subscriber?", "subscriptions", "(where:{active:{eq:true}})", "sum_bags_per_shipment"),
		question("coffee", "profile", "What is the shortest target development time in seconds across all roast profiles?", "roast_profiles", "", "min_development_target_seconds"),
	})
	add("validation", "pcb-fab", []gjeval.Task{
		question("fab", "panels", "How many panels are on orders that are either released or queued?", "fab_orders", "(where:{status:{in:[\"released\",\"queued\"]}})", "sum_panel_qty"),
		question("fab", "impedance", "What is the highest target impedance in ohms of any design with at least six layers?", "pcb_designs", "(where:{layer_count:{gte:6}})", "max_target_impedance_ohms"),
		question("fab", "minutes", "How many minutes are allocated to fab runs still in the planned state?", "fab_runs", "(where:{status:{eq:\"planned\"}})", "sum_planned_minutes"),
		question("fab", "scrap", "How many panels are in process and flagged for scrap?", "panels", "(where:{status:{eq:\"in_process\"},scrap_flag:{eq:true}})", "count_id"),
	})
	public, err := loadPublicEvalSuite()
	if err != nil {
		t.Fatal(err)
	}
	bySlug := map[string]gjeval.Task{}
	for _, task := range public.Tasks {
		bySlug[task.Slug] = task
	}
	// The 120-day and 180-day renewal tasks share a slug. The scenario
	// loader resolves the last occurrence. Pin the one used for these pairs.
	const renewals = "window-table-app-main-subscriptions-renews-at-subscriptions-0-count-id"
	if bySlug[renewals].ID != "gjv1_49725505908a38b16b27d7ab" {
		t.Fatal("the public renewal task no longer resolves to the frozen 180-day question")
	}
	var held []gjeval.Task
	for _, slug := range []string{
		"cross-source-need-account-health-1",
		"cross-source-need-urgent-sla",
		"aggregate-table-app-main-invoices-attempts-invoices-0-max-attempts",
		"aggregate-table-app-main-accounts-mrr-cents-accounts-0-avg-mrr-cents",
		renewals,
		"window-table-app-main-support-tickets-opened-at-support-tickets-0-count",
		"ranking-table-app-main-accounts-last-active-at-earliest-accounts-0-last",
		"ranking-table-app-main-usage-events-occurred-at-earliest-usage-events-0",
		"discovery-table-app-main-usage-events-kind-usage-events-0-count-id",
		"aggregate-table-app-main-accounts-last-active-at-accounts-0-max-last-act",
		"ranking-table-app-main-invoices-attempts-highest-invoices-0-attempts",
		"ranking-table-app-main-invoices-amount-cents-highest-invoices-0-amount-c",
		"aggregate-table-app-main-invoices-status-paid-avg-amount-cents-invoices",
		"aggregate-table-app-main-accounts-plan-growth-avg-mrr-cents-accounts-0-a",
		"window-table-app-main-usage-events-occurred-at-kind-api-call-90-usage-ev",
		"window-table-app-main-accounts-last-active-at-plan-enterprise-90-account",
		"ranking-table-app-main-users-last-login-at-earliest-users-0-last-login-a",
		"ranking-table-app-main-subscriptions-started-at-earliest-subscriptions-0",
		"discovery-table-app-main-payments-amount-cents-payments-0-count-id",
		"cross-source-file-high-sla",
	} {
		held = append(held, bySlug[slug])
	}
	add("test", "saas-ops", held)
	path := filepath.Join(dir, "manifest.json")
	lunaSave(t, path, manifest)
	return path
}

func TestLunaGEPA(t *testing.T) {
	t.Setenv("GO_ENV", "dev")
	t.Setenv("GJ_AGENT_MODEL", lunaModel)
	t.Setenv("GJ_AGENT_PROVIDER", "openai")
	t.Setenv("GJ_AGENT_API_KEY_ENV", "OPENAI_API_KEY")
	wiring := wiringFor(t, lunaWorkers, evalServeOptions{Step: true})
	ctx := t.Context()
	if os.Getenv("GJ_LUNA_LIVE") != "1" {
		manifest := lunaManifest(t, t.TempDir())
		for _, mode := range []string{"optimize", "test"} {
			set, err := loadScenarios(ctx, manifest, mode, 1, wiring)
			if err != nil {
				t.Fatal(err)
			}
			defer set.close()
			for split, tracks := range set.tracks {
				for _, track := range tracks {
					pool := track.server.pool
					if pool == nil {
						continue // The other mode owns this split.
					}
					instance := pool.instances[0]
					runner := track.server.runner
					runner.Client = pool.local[instance]
					task := track.levels[0]
					prep, err := runner.BeginEpisodeEnvironment(ctx, instance, task)
					if err != nil || prep.Oracle == nil || prep.Oracle.Value == "" {
						t.Errorf("%s/%s missing reference: %v", split, task.Slug, err)
					}
				}
			}
		}
		return
	}
	root := "../.graphjin-evals/luna-gepa"
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("experiment directory", dir)
	manifest := lunaManifest(t, dir)
	if os.Getenv("OPENAI_API_KEY") == "" {
		if err := loadDemoEnvFile("../.env", nil); err != nil {
			t.Fatal(err)
		}
	}
	client, err := gjagent.DefaultClientFactory(gjagent.Config{Provider: "openai", Model: lunaModel, APIKeyEnv: "OPENAI_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	// Verify the provider before spending time setting up the three demo databases.
	check, cancel := context.WithTimeout(ctx, 45*time.Second)
	_, err = client.Chat(check, map[string]any{"chat_prompt": []any{map[string]any{"role": "user", "content": "Reply OK."}}}, nil)
	cancel()
	if err != nil {
		t.Fatalf("Luna preflight failed: %v", err)
	}
	practice, err := loadScenarios(ctx, manifest, "optimize", 1, wiring)
	if err != nil {
		t.Fatal(err)
	}
	program := gjagent.TrainingProgram()
	engine := &lunaEngine{t: t, dir: dir, client: client}
	result, err := func() (any, error) {
		defer practice.close()
		return program.Optimize(practice.environment("optimize"), map[string]any{"context": ctx, "client": client, "engine": engine, "apply": false, "bootstrap": false, "maxMetricCalls": 20})
	}()
	if err != nil {
		t.Fatal(err)
	}
	lunaSave(t, filepath.Join(dir, "candidate.json"), result)
	before := lunaComponent(program)["current"]
	program.ApplyOptimization(result)
	selected := before != lunaComponent(program)["current"]
	if engine.proposal == nil {
		t.Fatal("GEPA did not generate a proposal")
	}
	if !selected {
		t.Log("GEPA retained the original. Measuring its rejected proposal separately for diagnosis.")
		// Preserve the actual optimizer result. Never describe a rejected
		// proposal as the selected system or choose one on held-out results.
		result = lunaProposalArtifact(engine.proposal)
	}
	test, err := loadScenarios(ctx, manifest, "test", lunaWorkers, wiring)
	if err != nil {
		t.Fatal(err)
	}
	defer test.close()
	lunaPairs(t, dir, test, wiring, client, result, selected, nil)
}

func lunaProposalArtifact(proposal map[string]any) any {
	return ax.Object(
		"artifactVersion", "axir-optimized-artifact-v1", "optimizerName", "GEPA",
		"optimizerVersion", "axir-gepa-v1", "componentMap", proposal,
		"metadata", ax.Object("selected", false), "provenance", ax.Object(), "evidence", ax.Object(),
	)
}

type lunaResult struct {
	TaskID, Slug, Arm string
	Passed            bool
	Reward            float64
	Queries           int
	Milliseconds      int64
	Tokens            gjeval.TokenUsage
	Correct           *bool
	Failure           string
}

func lunaPairs(t *testing.T, dir string, set *scenarioSet, wiring *evalServeWiring, client ax.AIClient, artifact any, selected bool, schedule []int) {
	env := set.environment("test")
	fixture := set.fingerprint("test")
	// Keep the same native Ax client for every stage, as in optimization.
	// The server binds each candidate to a fresh worker and resets its world.
	original := env.Policy
	env.Policy = func(ctx context.Context, w *scenarioWorld, a *ax.AxAgent, _ ax.AIClient, input, opts map[string]any) (any, error) {
		return original(ctx, w, a, client, input, opts)
	}
	opts := stepOptions(wiring, lunaWorkers, 7*time.Minute)
	opts.Split = "test"
	opts.Artifacts = map[string]any{"gepa": artifact}
	host, err := env.StepServer(opts, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Shutdown(context.Background())
	cases, err := env.Examples("test")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var rows []lunaResult
	record := func(t *testing.T, row lunaResult) {
		mu.Lock()
		defer mu.Unlock()
		rows = append(rows, row)
		lunaSave(t, filepath.Join(dir, "episodes.json"), rows)
	}
	runPair := func(t *testing.T, i, position int) {
		task := set.tracks["test"][i].levels[0]
		// Alternate order to balance warm-up and execution-time effects.
		order := []string{"baseline", "gepa"}
		if position%2 == 1 {
			order[0], order[1] = order[1], order[0]
		}
		for _, name := range order {
			req := map[string]any{"example": cases[i]}
			if name == "gepa" {
				req["candidate"] = name
			}
			start := time.Now()
			status, r := postStepJSON(t, host.ServeHTTP, "/step/reset", req)
			elapsed := time.Since(start).Milliseconds()
			if status != 200 || !r.Done || r.Status != "completed" || r.Score == nil || r.Grade == nil || r.TaskID != task.ID || set.fingerprint("test") != fixture {
				t.Fatalf("unscored pair %s %s: status %d, result %s", task.Slug, name, status, r.Status)
			}
			record(t, lunaResult{
				TaskID: task.ID, Slug: task.Slug, Arm: name, Passed: r.Passed, Reward: *r.Score,
				Queries: len(r.Grade.ExecutedQueries), Milliseconds: elapsed, Tokens: r.Grade.Tokens,
				Correct: r.Grade.Vector.GroundTruth, Failure: r.Grade.FailureCategory,
			})
			t.Logf("%d/%d %s %s pass=%t reward=%.3f", i+1, len(cases), task.Slug, name, r.Passed, *r.Score)
		}
	}
	var wg sync.WaitGroup
	for worker := range lunaWorkers {
		wg.Go(func() {
			for position := worker; position < len(cases); position += lunaWorkers {
				i := position
				if schedule != nil {
					i = schedule[position]
				}
				if !t.Run(set.tracks["test"][i].levels[0].Slug, func(t *testing.T) { runPair(t, i, position) }) {
					return
				}
			}
		})
	}
	wg.Wait()
	if t.Failed() || len(rows) != 2*len(cases) {
		t.Fatal("incomplete comparison")
	}
	var improvements, regressions int
	totals := map[string]*lunaTotal{"baseline": {}, "gepa": {}}
	pairs := map[string]map[string]bool{}
	for _, row := range rows {
		totals[row.Arm].add(row)
		if pairs[row.TaskID] == nil {
			pairs[row.TaskID] = map[string]bool{}
		}
		pairs[row.TaskID][row.Arm] = row.Passed
	}
	for _, pair := range pairs {
		if len(pair) != 2 {
			t.Fatal("missing paired result")
		}
		if pair["baseline"] && !pair["gepa"] {
			regressions++
		}
		if !pair["baseline"] && pair["gepa"] {
			improvements++
		}
	}
	report := map[string]any{"model": lunaModel, "proposal_selected": selected, "fixture": fixture, "pairs": len(cases), "improvements": improvements, "regressions": regressions,
		"change_percentage_points": 100 * float64(improvements-regressions) / float64(len(cases)), "arms": totals,
		"pricing": "Estimated USD at Ax 25.6.19 standard rates, excluding optimization and cache discounts"}
	lunaSave(t, filepath.Join(dir, "comparison.json"), report)
	data, _ := json.Marshal(report)
	t.Log(string(data))
}

type lunaTotal struct {
	Passed, Correct, Queries, N int
	MeanReward, MeanMS          float64
	Prompt, Completion          int64
	EstimatedUSD                *float64
	missing                     bool
}

func (s *lunaTotal) add(r lunaResult) {
	s.N++
	if r.Passed {
		s.Passed++
	}
	if r.Correct != nil && *r.Correct {
		s.Correct++
	}
	s.MeanReward += (r.Reward - s.MeanReward) / float64(s.N)
	s.MeanMS += (float64(r.Milliseconds) - s.MeanMS) / float64(s.N)
	s.Queries += r.Queries
	// Ax reports only uncached input in Prompt. The provider's Total includes
	// cached input too, which we need for an estimate before cache discounts.
	input := r.Tokens.Total - r.Tokens.Completion
	s.Prompt += input
	s.Completion += r.Tokens.Completion
	if input <= 0 || input < r.Tokens.Prompt || r.Tokens.Completion <= 0 {
		s.missing = true
		s.EstimatedUSD = nil
	}
	if !s.missing {
		cost := (0.10*float64(s.Prompt) + 0.50*float64(s.Completion)) / 1e6
		s.EstimatedUSD = &cost
	}
}

func TestLunaProposal(t *testing.T) {
	program := gjagent.TrainingProgram()
	const rule = "Use the supplied data."
	artifact := lunaProposalArtifact(ax.Object(lunaExecutor, rule))
	data, err := json.Marshal(artifact)
	if err != nil {
		t.Fatal(err)
	}
	program.ApplyOptimization(string(data))
	if got := lunaComponent(program)["current"]; got != rule {
		t.Fatalf("executor received %q, want %q", got, rule)
	}
}

func TestLunaTotals(t *testing.T) {
	var totals lunaTotal
	totals.add(lunaResult{Passed: true, Tokens: gjeval.TokenUsage{Prompt: 12, Completion: 1348, Total: 32552}})
	if totals.Prompt != 31204 || totals.EstimatedUSD == nil || math.Abs(*totals.EstimatedUSD-0.0037944) > 1e-12 {
		t.Fatalf("unexpected input or cost for cached prompt: %+v", totals)
	}
	totals.add(lunaResult{})
	if totals.EstimatedUSD != nil {
		t.Fatal("incomplete usage should leave cost unknown")
	}
}
