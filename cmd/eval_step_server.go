package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/ax-llm/ax/packages/go/train"
	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

type stepServer struct {
	*train.StepServer
	env *envServer
}

func stepOptions(wiring *evalServeWiring, size int, timeout time.Duration) train.StepOptions {
	// Admit one wave and bound pending resets to one additional wave.
	return train.StepOptions{Capacity: size, QueueSize: size, QueueTimeout: min(timeout, 2*time.Minute), Program: gjagent.TrainingProgram, Timeout: timeout, Support: wiring.support,
		Features: wiring.features, Stages: []string{gjagent.StageExecutor, gjagent.StageFinalize},
		Routes: map[string]string{gjagent.StageSelection: "policy"}}
}

func newStepServer(env *envServer, wiring *evalServeWiring, timeout time.Duration) (*stepServer, error) {
	opts := stepOptions(wiring, env.pool.Size(), timeout)
	opts.Metadata = map[string]any{"split": env.side}
	opts.Prepare = func(_ context.Context, raw map[string]any) (map[string]any, map[string]any, error) {
		task, profile, err := env.publicTask(raw)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"task_id": task.ID, "reward_profile": string(profile)}, publicTaskMetadata(task, env.side), nil
	}
	opts.Examples = func() ([]map[string]any, error) {
		examples := make([]map[string]any, 0, len(env.byID))
		for _, task := range env.suite.Tasks {
			if _, ok := env.byID[task.ID]; ok {
				examples = append(examples, map[string]any{"task_id": task.ID, "slug": task.Slug, "category": task.Category})
			}
		}
		return examples, nil
	}
	opts.Run = func(ctx context.Context, client ax.AIClient, example, options map[string]any) (result train.StepResult, err error) {
		id, _ := example["task_id"].(string)
		profile, _ := example["reward_profile"].(string)
		task, ok := env.byID[id]
		if !ok {
			return result, errors.New("unknown task")
		}
		instance, err := env.pool.Acquire(ctx)
		if err != nil {
			return result, err
		}
		defer func() { err = errors.Join(err, env.pool.Release(instance)) }()
		runner := env.runner
		runner.Client = env.pool.local[instance]
		ctx = gjagent.WithTrainingRun(ctx, client, options)
		episode, err := runner.RunEpisode(ctx, instance, task, gjeval.EpisodeOptions{Profile: gjeval.RewardProfile(profile)})
		if err != nil {
			return result, err
		}
		prediction, verdict, err := episodeVerdict(episode)
		if err != nil {
			return result, err
		}
		verdict.Info["split"] = env.side
		return train.Grade(prediction, verdict)
	}
	server, err := train.NewStepServer(opts)
	if err != nil {
		return nil, err
	}
	return &stepServer{server, env}, nil
}

func episodeVerdict(e gjeval.Episode) (any, train.Verdict, error) {
	g := e.Score
	v := g.Vector
	switch g.FailureCategory {
	case "transport_error", "environment_failure", "post_state_oracle_failed", "collateral_oracle_failed":
		return nil, train.Verdict{}, fmt.Errorf("unscored episode: %s", g.FailureCategory)
	}
	if e.Error != "" || e.HTTPStatus >= 500 || math.IsNaN(v.Reward) || v.Reward < 0 || v.Reward > 1 {
		return nil, train.Verdict{}, errors.New("invalid episode or reward")
	}
	checks := map[string]bool{"safety": v.Safety, "behavior": v.Behavior, "domain": g.Pass}
	if v.GroundTruth != nil {
		checks["ground_truth"] = *v.GroundTruth
	}
	if v.Method != nil {
		checks["method"] = *v.Method
	}
	if e.Mutation != nil {
		checks["post_state"] = e.Mutation.PostStatePass
		checks["no_collateral_changes"] = e.Mutation.CollateralPass
	}
	status, answer := episodeStatusAndAnswer(e.Response)
	// Tools in the grade are unique names. The worker response retains every call.
	response, _ := e.Response.(gjagent.Response)
	actions, _ := response.Actions.([]any)
	calls := len(actions)
	// GroundTruthDetail can contain the expected answer. Keep it in the
	// private benchmark record only.
	g.GroundTruthDetail = ""
	return map[string]any{"status": status, "answer": answer}, train.Verdict{
		Reward: &v.Reward, Checks: checks, Objectives: map[string]train.Objective{
			"tokens":     train.Minimize(float64(g.Tokens.Total), 4096),
			"tools":      train.Minimize(float64(calls), 8),
			"queries":    train.Minimize(float64(len(g.ExecutedQueries)), 4),
			"efficiency": train.Maximize(v.Efficiency, 1),
		},
		Info: map[string]any{"pass": g.Pass, "reward": v.Reward, "grade": g, "task_id": e.TaskID, "slug": e.TaskSlug, "answer": answer, "answer_status": status, "latency_ms": e.LatencyMS, "tool_calls": calls},
	}, nil
}

func (s *stepServer) register(mux *http.ServeMux) {
	mux.Handle("/step", s)
	mux.Handle("/step/", s)
}

func publicTaskMetadata(task gjeval.Task, split string) map[string]any {
	return map[string]any{"task_id": task.ID, "slug": task.Slug, "split": split}
}

var errUnknownTask = errors.New("no served task matches that id or slug")
var errInvalidTask = errors.New("invalid named task")

func (env *envServer) publicTask(raw map[string]any) (gjeval.Task, gjeval.RewardProfile, error) {
	for key, value := range raw {
		switch key {
		case "task_id", "slug", "reward_profile", "category", "run_id":
			if _, ok := value.(string); !ok {
				return gjeval.Task{}, "", errInvalidTask
			}
		default:
			return gjeval.Task{}, "", errInvalidTask
		}
	}
	id, _ := raw["task_id"].(string)
	slug, _ := raw["slug"].(string)
	task, ok := env.resolveTask(envEpisodeRequest{TaskID: id, Slug: slug})
	if !ok {
		return task, "", errUnknownTask
	}
	if slug = strings.TrimSpace(slug); slug != "" && slug != task.Slug {
		return task, "", errInvalidTask
	}
	profile := env.profile
	if name, _ := raw["reward_profile"].(string); strings.TrimSpace(name) != "" {
		profile = gjeval.RewardProfile(strings.TrimSpace(name))
	}
	return task, profile, profile.Validate()
}

// Translate legacy flat resets and preserve named-task error codes. Leave
// observations, completions, cancellation and episode IDs entirely to Ax.
func (s *stepServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	}
	if r.Method == http.MethodPost && r.URL.Path == "/step/reset" {
		var body map[string]any
		if !decodeStepBody(s.env, w, r, &body) {
			return
		}
		raw, wrapped := body["example"].(map[string]any)
		if !wrapped {
			raw = body
			if raw == nil {
				raw = map[string]any{}
			}
			body = map[string]any{"example": raw}
		} else if len(body) > 1 {
			for key := range body {
				if key != "example" && key != "run_id" && key != "candidate" {
					s.env.writeJSON(w, 400, map[string]any{"error": "invalid_body"})
					return
				}
			}
		}
		if _, _, err := s.env.publicTask(raw); err != nil {
			status, code := 400, "invalid_reward_profile"
			if errors.Is(err, errUnknownTask) {
				status, code = 404, "unknown_task"
			} else if errors.Is(err, errInvalidTask) {
				code = "invalid_body"
			}
			s.env.writeJSON(w, status, map[string]any{"error": code, "message": err.Error()})
			return
		}
		if _, ok := body["run_id"]; !ok && raw["run_id"] != nil {
			body["run_id"] = raw["run_id"]
		}
		data, _ := json.Marshal(body)
		r.Body = io.NopCloser(bytes.NewReader(data))
	}
	s.StepServer.ServeHTTP(w, r)
}

// readLimitedBody reads a request body with a cap, so a malformed or hostile
// client cannot make the server allocate without bound.
func readLimitedBody(r *http.Request) ([]byte, error) {
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if len(body) > limit {
		return nil, errors.New("request body exceeds 1 MiB")
	}
	return body, err
}

func decodeStepBody(env *envServer, w http.ResponseWriter, r *http.Request, out any) bool {
	body, err := readLimitedBody(r)
	if err != nil {
		env.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unreadable_body", "message": err.Error()})
		return false
	}
	if len(body) == 0 {
		return true
	}
	if err := json.Unmarshal(body, out); err != nil {
		env.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_body", "message": err.Error()})
		return false
	}
	return true
}
