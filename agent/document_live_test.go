package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type documentTrial struct {
	Case     string        `json:"case"`
	Group    string        `json:"group"`
	Repeat   int           `json:"repeat"`
	Position int           `json:"position"`
	Jev      bool          `json:"jev"`
	Eligible bool          `json:"eligible"`
	Correct  bool          `json:"correct"`
	MS       int64         `json:"ms"`
	Stats    DocumentStats `json:"stats"`
	Error    string        `json:"error,omitempty"`
}

func runDocumentTrial(ctx context.Context, c documentCase, cfg Config, repeat, position int) documentTrial {
	r := documentTrial{Case: c.name, Group: c.group, Repeat: repeat, Position: position, Jev: cfg.Selection.Documents, Eligible: c.goal.Selected == "" && len(c.goal.Document.Blocks) > 1}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	start := time.Now()
	d, s, err := DraftDocument(ctx, cfg, c.goal)
	r.Stats = s
	r.MS = time.Since(start).Milliseconds()
	if err == nil && (c.group == "sheets" || (c.group == "rolling" || c.group == "maintenance" || c.group == "workspace" || c.group == "batch" || c.group == "replay") && slices.ContainsFunc(d.Blocks, func(b DocumentBlock) bool { return b.Sheet != nil })) {
		err = c.checkCalculatedSheets(ctx, d)
	} else if err == nil {
		err = c.check(d)
	}
	r.Correct = err == nil
	switch {
	case err != nil:
		r.Error = err.Error()
	case s.Author != cfg.DocumentAuthor || s.Usage.TotalTokens <= s.Selection.TotalTokens:
		r.Error = "author or usage mismatch"
	case cfg.DocumentAuthor == DocumentAuthorAgent && (s.DistillerCalls == 0 || s.ExecutorCalls == 0 || s.ResponderCalls == 0):
		r.Error = "missing AxAgent stage"
	case s.Fallback || (s.DecisionCalls > 0) != (r.Jev && r.Eligible) || s.DecisionCalls > 0 && s.Selection.TotalTokens == 0:
		r.Error = "selector failure or routing mismatch"
	}
	return r
}

func documentEvalInt(t *testing.T, name string, def, limit int) int {
	t.Helper()
	if v := os.Getenv(name); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > limit {
			t.Fatalf("%s must be 1 to %d", name, limit)
		}
		return n
	}
	return def
}

// Keep cases independent. Run an entire matched set serially, rotating which
// arm goes first so that no single program always warms the provider cache.
func TestLiveDocumentPaired(t *testing.T) {
	if os.Getenv("GJ_DOCUMENT_LIVE") != "1" {
		t.Skip("scripts/agent-document-eval.sh")
	}
	cfg := Config{Provider: "openai", Model: os.Getenv("GJ_DOCUMENT_MODEL"), APIKeyEnv: "OPENAI_API_KEY", Selection: SelectionConfig{Provider: "typesafe", Model: os.Getenv("GJ_DOCUMENT_SELECTOR"), APIKeyEnv: "TYPESAFE_API_KEY"}}
	repeats := documentEvalInt(t, "GJ_DOCUMENT_REPEATS", 1, 20)
	workers := documentEvalInt(t, "GJ_DOCUMENT_WORKERS", 3, 8)
	cases := documentCases()
	if group := os.Getenv("GJ_DOCUMENT_GROUP"); group != "" {
		cases = slices.DeleteFunc(cases, func(c documentCase) bool { return c.group != group })
		if len(cases) == 0 {
			t.Fatalf("unknown document group %q", group)
		}
	}
	conversationKinds := map[string]string{}
	realtimeCreate := map[string]bool{}
	collabCreate := map[string]bool{}
	formCreate := map[string]bool{}
	sheetCreate := map[string]bool{}
	for _, c := range cases {
		if c.group == "conversation" {
			kind := "edit"
			if len(c.goal.Document.Blocks) == 0 {
				kind = "create"
			} else if p := c.goal.Selection; p != nil {
				kind = "block"
				if p.Cell != "" {
					kind = "cell"
				} else if p.End != 0 {
					kind = "text"
				}
			}
			conversationKinds[c.name] = kind
		}
		if c.group == "realtime" && len(c.goal.Document.Blocks) == 0 {
			realtimeCreate[c.name] = true
		}
		if c.group == "collaboration" && len(c.goal.Document.Blocks) == 0 {
			collabCreate[c.name] = true
		}
		if c.group == "forms" && len(c.goal.Document.Blocks) == 0 {
			formCreate[c.name] = true
		}
		if c.group == "sheets" && len(c.goal.Document.Blocks) == 0 {
			sheetCreate[c.name] = true
		}
	}
	type armConfig struct {
		author string
		jev    bool
	}
	arms := []armConfig{{DocumentAuthorGen, false}, {DocumentAuthorGen, true}, {DocumentAuthorAgent, false}, {DocumentAuthorAgent, true}}
	order := []int{0, 1, 3, 2}
	if os.Getenv("GJ_DOCUMENT_JEV") == "off" || os.Getenv("TYPESAFE_API_KEY") == "" {
		arms = slices.DeleteFunc(arms, func(a armConfig) bool { return a.jev })
		order = []int{0, 1}
		cfg.Selection = SelectionConfig{}
	}
	results := make([]documentTrial, len(cases)*repeats*len(arms))
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range workers {
		wg.Go(func() {
			for j := range jobs {
				i, rep := j%len(cases), j/len(cases)
				for pos, step := range order {
					arm := arms[(i+rep+step)%len(arms)]
					testCfg := cfg
					testCfg.DocumentAuthor, testCfg.Selection.Documents = arm.author, arm.jev
					r := runDocumentTrial(t.Context(), cases[i], testCfg, rep+1, pos+1)
					results[j*len(arms)+pos] = r
					t.Logf("trial %s", stringify(r))
					if r.Error != "" {
						t.Errorf("%s repeat %d %s jev=%t: %s", r.Case, r.Repeat, arm.author, arm.jev, r.Error)
					}
				}
			}
		})
	}
	for j := range len(cases) * repeats {
		jobs <- j
	}
	close(jobs)
	wg.Wait()
	if path := os.Getenv("GJ_DOCUMENT_REPORT"); path != "" {
		raw, err := json.MarshalIndent(map[string]any{"author_model": cfg.Model, "selector_model": cfg.Selection.Model, "workers": workers, "repeats": repeats, "trials": results}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(raw, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range arms {
		conversation := map[string][]documentTrial{}
		var replay, replayCreates, replayEdits []documentTrial
		var batch, batchCreates, batchEdits []documentTrial
		var workspace, workspaceCreates, workspaceEdits, workspaceTargeted []documentTrial
		var maintenance, maintenanceCreates, maintenanceEdits []documentTrial
		var rolling, rollingCreates, rollingEdits []documentTrial
		var realtime, realtimeCreates, realtimeEdits, realtimeEligible []documentTrial
		var collab, collabCreates, collabEdits, collabEligible []documentTrial
		var forms, formCreates, formEdits, formEligible []documentTrial
		var all, eligible, create, edit, controls, filteredEdits, sheets, sheetCreates, sheetEdits, sheetEligible []documentTrial
		for _, r := range results {
			if a.author != r.Stats.Author || a.jev != r.Jev {
				continue
			}
			all = append(all, r)
			if r.Eligible {
				eligible = append(eligible, r)
			}
			switch r.Group {
			case "replay":
				replay = append(replay, r)
				if r.Eligible {
					replayEdits = append(replayEdits, r)
				} else {
					replayCreates = append(replayCreates, r)
				}
			case "batch":
				batch = append(batch, r)
				if r.Eligible {
					batchEdits = append(batchEdits, r)
				} else {
					batchCreates = append(batchCreates, r)
				}
			case "workspace":
				workspace = append(workspace, r)
				if strings.HasPrefix(r.Case, "workspace-create-") {
					workspaceCreates = append(workspaceCreates, r)
				} else {
					workspaceEdits = append(workspaceEdits, r)
					if !r.Eligible {
						workspaceTargeted = append(workspaceTargeted, r)
					}
				}
			case "maintenance":
				maintenance = append(maintenance, r)
				if r.Eligible {
					maintenanceEdits = append(maintenanceEdits, r)
				} else {
					maintenanceCreates = append(maintenanceCreates, r)
				}
			case "rolling":
				rolling = append(rolling, r)
				if r.Eligible {
					rollingEdits = append(rollingEdits, r)
				} else {
					rollingCreates = append(rollingCreates, r)
				}
			case "conversation":
				kind := conversationKinds[r.Case]
				conversation[kind] = append(conversation[kind], r)
				conversation["all"] = append(conversation["all"], r)
			case "realtime":
				realtime = append(realtime, r)
				if r.Eligible {
					realtimeEligible = append(realtimeEligible, r)
				}
				if realtimeCreate[r.Case] {
					realtimeCreates = append(realtimeCreates, r)
				} else {
					realtimeEdits = append(realtimeEdits, r)
				}
			case "collaboration":
				collab = append(collab, r)
				if r.Eligible {
					collabEligible = append(collabEligible, r)
				}
				if collabCreate[r.Case] {
					collabCreates = append(collabCreates, r)
				} else {
					collabEdits = append(collabEdits, r)
				}
			case "forms":
				forms = append(forms, r)
				if r.Eligible {
					formEligible = append(formEligible, r)
				}
				if formCreate[r.Case] {
					formCreates = append(formCreates, r)
				} else {
					formEdits = append(formEdits, r)
				}
			case "sheets":
				sheets = append(sheets, r)
				if r.Eligible {
					sheetEligible = append(sheetEligible, r)
				}
				if sheetCreate[r.Case] {
					sheetCreates = append(sheetCreates, r)
				} else {
					sheetEdits = append(sheetEdits, r)
				}
			case "create":
				create = append(create, r)
			case "controls":
				controls = append(controls, r)
				if r.Eligible {
					filteredEdits = append(filteredEdits, r)
				}
			case "edit":
				edit = append(edit, r)
			}
		}
		if len(all) != len(cases)*repeats {
			t.Fatalf("incomplete arm %s jev=%t got %d trials", a.author, a.jev, len(all))
		}
		reportDocumentTrials(t, "all", all)
		reportDocumentTrials(t, "eligible", eligible)
		reportDocumentTrials(t, "complex-create", create)
		reportDocumentTrials(t, "complex-edit", edit)
		reportDocumentTrials(t, "controls", controls)
		reportDocumentTrials(t, "controls-eligible", filteredEdits)
		reportDocumentTrials(t, "replay", replay)
		reportDocumentTrials(t, "replay-create", replayCreates)
		reportDocumentTrials(t, "replay-edit", replayEdits)
		reportDocumentTrials(t, "batch", batch)
		reportDocumentTrials(t, "batch-create", batchCreates)
		reportDocumentTrials(t, "batch-edit", batchEdits)
		reportDocumentTrials(t, "workspace", workspace)
		reportDocumentTrials(t, "workspace-create", workspaceCreates)
		reportDocumentTrials(t, "workspace-edit", workspaceEdits)
		reportDocumentTrials(t, "workspace-selected", workspaceTargeted)
		reportDocumentTrials(t, "maintenance", maintenance)
		reportDocumentTrials(t, "maintenance-create", maintenanceCreates)
		reportDocumentTrials(t, "maintenance-edit", maintenanceEdits)
		reportDocumentTrials(t, "rolling", rolling)
		reportDocumentTrials(t, "rolling-create", rollingCreates)
		reportDocumentTrials(t, "rolling-edit", rollingEdits)
		reportDocumentTrials(t, "sheets", sheets)
		reportDocumentTrials(t, "sheets-create", sheetCreates)
		reportDocumentTrials(t, "sheets-edit", sheetEdits)
		reportDocumentTrials(t, "sheets-eligible", sheetEligible)
		for _, kind := range []string{"all", "create", "block", "cell", "text", "edit"} {
			reportDocumentTrials(t, "conversation-"+kind, conversation[kind])
		}
		reportDocumentTrials(t, "realtime", realtime)
		reportDocumentTrials(t, "realtime-create", realtimeCreates)
		reportDocumentTrials(t, "realtime-edit", realtimeEdits)
		reportDocumentTrials(t, "realtime-eligible", realtimeEligible)
		reportDocumentTrials(t, "collaboration", collab)
		reportDocumentTrials(t, "collaboration-create", collabCreates)
		reportDocumentTrials(t, "collaboration-edit", collabEdits)
		reportDocumentTrials(t, "collaboration-eligible", collabEligible)
		reportDocumentTrials(t, "forms", forms)
		reportDocumentTrials(t, "forms-create", formCreates)
		reportDocumentTrials(t, "forms-edit", formEdits)
		reportDocumentTrials(t, "forms-eligible", formEligible)
	}
}

func reportDocumentTrials(t *testing.T, scope string, trials []documentTrial) {
	t.Helper()
	if len(trials) == 0 {
		return
	}
	var times, selectionMS []int64
	var tokens, selector, calls int64
	var correct, first, repairs, failures, empty, inspections, bytes int
	for _, r := range trials {
		s := r.Stats
		times = append(times, r.MS)
		if r.Correct {
			correct++
			if s.AuthorCalls == 1 {
				first++
			}
		}
		if s.AuthorCalls > 1 {
			repairs++
		}
		if s.Fallback {
			failures++
		}
		if s.NoMatch {
			empty++
		}
		if s.DecisionCalls > 0 {
			selectionMS = append(selectionMS, s.DecisionMS)
		}
		inspections += s.Inspections
		bytes += s.ContextBytes
		tokens += s.Usage.TotalTokens - s.Selection.TotalTokens
		selector += s.Selection.TotalTokens
		calls += s.Usage.LLMCalls - s.Selection.LLMCalls
	}
	median := func(values []int64) int64 {
		n := len(values)
		if n == 0 {
			return 0
		}
		return (values[(n-1)/2] + values[n/2]) / 2
	}
	slices.Sort(times)
	slices.Sort(selectionMS)
	n := len(trials)
	t.Logf("scope=%s author=%s jev=%t passed=%d/%d first=%d repairs=%d inspections=%d author_tokens=%d decision_tokens=%d author_model_calls=%d context_bytes=%d fallback=%d no_match=%d decision_median_ms=%d median_ms=%d p95_ms=%d",
		scope, trials[0].Stats.Author, trials[0].Jev, correct, n, first, repairs, inspections, tokens, selector, calls, bytes, failures, empty, median(selectionMS), median(times), times[(95*n+99)/100-1])
}
