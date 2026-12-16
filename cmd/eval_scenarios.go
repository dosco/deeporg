package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/ax-llm/ax/packages/go/train"
	gjagent "github.com/dosco/graphjin/agent/v3"
	gjeval "github.com/dosco/graphjin/agent/v3/eval"
)

// One manifest describes the partition. Only the selected split's worlds
// are booted. Each row in Tracks is a seed, each column a prerequisite level.
type scenarioFixture struct {
	Organization string     `json:"organization"`
	World        string     `json:"world"`
	Project      string     `json:"project"`
	Suite        string     `json:"suite"`
	Freeze       string     `json:"freeze_time"`
	Tracks       [][]string `json:"tracks"`
}

type scenarioTrack struct {
	server *envServer
	levels []gjeval.Task
}

// Detect copies of the same seed under different project/organization names.
func seedFingerprint(project string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(os.DirFS(project), "seed", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("non-regular seed %s", path)
		}
		b, err := os.ReadFile(filepath.Join(project, path))
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s:%x\n", path, sha256.Sum256(b))
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

type scenarioSet struct {
	tracks  map[string][]scenarioTrack
	max     uint32
	servers []*envServer
}

func (set *scenarioSet) fingerprint(split string) string {
	h := sha256.New()
	for _, track := range set.tracks[split] {
		_ = json.NewEncoder(h).Encode(track.server.pool.instances[0].Fingerprint())
		fmt.Fprintln(h, track.server.freezeTime)
		for _, task := range track.levels {
			_ = json.NewEncoder(h).Encode(task)
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (set *scenarioSet) close() {
	for i := len(set.servers) - 1; i >= 0; i-- {
		_ = set.servers[i].pool.Close()
	}
}

func loadScenarios(ctx context.Context, path, mode string, size int, wiring *evalServeWiring) (*scenarioSet, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var manifest map[string][]scenarioFixture
	if err = json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}
	set := &scenarioSet{tracks: map[string][]scenarioTrack{}}
	success := false
	defer func() {
		if !success {
			set.close()
		}
	}()
	owners := map[string]string{}
	for split, fixtures := range manifest {
		if split != "train" && split != "validation" && split != "test" {
			return nil, fmt.Errorf("unknown split %q", split)
		}
		claim := func(kind, id string) error {
			key := kind + "/" + strings.ToLower(strings.TrimSpace(id))
			if strings.TrimSpace(id) == "" {
				return fmt.Errorf("missing %s in %s", kind, split)
			}
			if other := owners[key]; other != "" && other != split {
				return fmt.Errorf("%s shared by %s and %s", key, other, split)
			}
			owners[key] = split
			return nil
		}
		for _, f := range fixtures {
			if f.Freeze == "" || f.Project == "" || len(f.Tracks) == 0 {
				return nil, errors.New("each fixture requires project, freeze_time and tracks")
			}
			abs := func(name string) string {
				if filepath.IsAbs(name) {
					return name
				}
				return filepath.Join(filepath.Dir(path), name)
			}
			project, err := filepath.EvalSymlinks(abs(f.Project))
			if err != nil {
				return nil, err
			}
			fingerprint, err := seedFingerprint(project)
			if err != nil {
				return nil, err
			}
			if err = claim("fixture", fingerprint); err != nil {
				return nil, err
			}
			suitePath := f.Suite
			if suitePath != envSuiteEmbedded && suitePath != DeepContosoBenchmarkSlug {
				suitePath = abs(suitePath)
			}
			suite, _, err := resolveEnvSuite(suitePath)
			if err != nil {
				return nil, err
			}
			for kind, id := range map[string]string{"organization": f.Organization, "world": f.World, "project": project, "suite": gjeval.SuiteFingerprint(suite)} {
				if err = claim(kind, id); err != nil {
					return nil, err
				}
			}
			server, err := newEnvServer(suite, gjeval.RewardProfileRL, "train", nil, f.Freeze)
			if err != nil {
				return nil, err
			}
			var selected []gjeval.Task
			for _, row := range f.Tracks {
				if set.max == 0 {
					set.max = uint32(len(row))
				}
				if len(row) == 0 || len(row) != int(set.max) {
					return nil, errors.New("tracks must share a positive number of difficulty levels")
				}
				track := scenarioTrack{server: server}
				for _, slug := range row {
					task, ok := server.bySlug[slug]
					if !ok {
						return nil, fmt.Errorf("unknown scenario task %q", slug)
					}
					for kind, id := range map[string]string{"family": task.Provenance.Source, "task": task.ID, "prompt": task.Prompt} {
						if err = claim(kind, id); err != nil {
							return nil, err
						}
					}
					if task.NeedID != "" {
						if err = claim("need", task.NeedID); err != nil {
							return nil, err
						}
					}
					if len(task.Turns) > 0 {
						return nil, errors.New("worker scenarios require a single question")
					}
					track.levels = append(track.levels, task)
					selected = append(selected, task)
				}
				set.tracks[split] = append(set.tracks[split], track)
			}
			if mode != split && !(mode == "optimize" && split != "test") {
				continue
			}
			suite.Tasks = selected
			writable, reactive, _ := evalSuiteEnvironmentRequirements(suite)
			spec := gjeval.EnvSpec{Target: gjeval.TargetDemo, ConfigPath: project, Seed: suite.Generator.Seed,
				FreezeTime: f.Freeze, Resettable: true, Writable: writable, Reactive: reactive, AgentTimeoutSeconds: 360}
			server.pool, err = newEvalInstancePool(ctx, wiring.envFor, spec, size)
			if err != nil {
				return nil, err
			}
			set.servers = append(set.servers, server)
			if err = assertSuiteMatchesWorld(suite, server.pool.instances[0].Fingerprint(), false); err != nil {
				return nil, err
			}
		}
	}
	if mode == "optimize" && (len(set.tracks["train"]) == 0 || len(set.tracks["validation"]) == 0) {
		return nil, errors.New("optimization requires training and validation tracks")
	}
	if len(set.servers) == 0 {
		return nil, fmt.Errorf("no fixtures for %s", mode)
	}
	success = true
	return set, nil
}

type scenarioWorld struct {
	split    string
	pool     *evalInstancePool
	instance gjeval.Instance
	runner   gjeval.Runner
	task     gjeval.Task
	prep     gjeval.EpisodePrep
	episode  gjeval.Episode
}

func (set *scenarioSet) environment(split string) train.Environment[*scenarioWorld] {
	mode := split
	if mode == "optimize" {
		mode = "train"
	}
	counts := map[string]uint32{}
	for side, rows := range set.tracks {
		if len(rows) > 0 && (side == mode || (split == "optimize" && side == "validation")) {
			counts[side] = uint32(len(rows))
		}
	}
	return train.Environment[*scenarioWorld]{
		Counts: counts, Difficulty: 1,
		Setup: func(ctx context.Context, s train.Scenario) (*scenarioWorld, error) {
			if s.Split != mode && !(split == "optimize" && s.Split == "validation") {
				return nil, errors.New("split is not mounted")
			}
			rows := set.tracks[s.Split]
			if s.Difficulty == 0 || int(s.Seed/3) >= len(rows) || s.Difficulty > set.max {
				return nil, errors.New("scenario outside fixture set")
			}
			track := rows[s.Seed/3]
			pool := track.server.pool
			if pool == nil {
				return nil, errors.New("split is not mounted")
			}
			instance, err := pool.Acquire(ctx)
			if err != nil {
				return nil, err
			}
			runner := track.server.runner
			runner.Client = pool.local[instance]
			return &scenarioWorld{split: s.Split, pool: pool, instance: instance, runner: runner, task: track.levels[s.Difficulty-1]}, nil
		},
		Reset: func(ctx context.Context, w *scenarioWorld, _ train.Scenario) error {
			// Writes already reset in BeginEpisodeEnvironment. Always restore for
			// reads too, since a previous attempt may have been a cancelled write.
			if w.task.Mutation == nil {
				snapshot, ok := w.instance.(gjeval.ResettableInstance)
				if !ok {
					return errors.New("scenario requires an isolated snapshot")
				}
				if err := snapshot.Reset(ctx); err != nil {
					return err
				}
			}
			var err error
			w.prep, err = w.runner.BeginEpisodeEnvironment(ctx, w.instance, w.task)
			return err
		},
		GenerateTask: func(_ context.Context, w *scenarioWorld, _ train.Scenario) (train.Task, error) {
			return train.Task{Input: map[string]any{"instruction": w.task.Prompt},
				Expected: []any{w.task.ID, w.instance.Fingerprint(), w.prep.Oracle, w.prep.CollateralBefore, w.task.Mutation}}, nil
		},
		Program: func(*scenarioWorld) *ax.AxAgent { return gjagent.TrainingProgram() },
		Policy: func(ctx context.Context, w *scenarioWorld, _ *ax.AxAgent, client ax.AIClient, input, opts map[string]any) (any, error) {
			if client == nil || input["instruction"] != w.task.Prompt {
				return nil, errors.New("missing policy or changed input")
			}
			ctx = gjagent.WithTrainingRun(ctx, client, opts)
			w.episode = w.runner.RunPreparedEpisode(ctx, w.instance, w.task, w.prep, gjeval.EpisodeOptions{Profile: gjeval.RewardProfileRL})
			status, answer := episodeStatusAndAnswer(w.episode.Response)
			return map[string]any{"status": status, "answer": answer}, ctx.Err()
		},
		Verify: func(_ context.Context, w *scenarioWorld, _ train.Task, _ any, _ []map[string]any) (train.Verdict, error) {
			_, v, err := episodeVerdict(w.episode)
			if err == nil {
				v.Info["split"] = w.split
			}
			return v, err
		},
		Teardown: func(ctx context.Context, w *scenarioWorld) error {
			// Ax supplies a cancellation-free context, even after an interrupted write.
			var err error
			if w.prep.Resettable != nil {
				err = w.prep.Resettable.Reset(ctx)
			}
			return errors.Join(err, w.pool.Release(w.instance))
		},
	}
}
