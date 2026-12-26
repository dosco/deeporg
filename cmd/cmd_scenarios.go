package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	ax "github.com/ax-llm/ax/packages/go"
	"github.com/ax-llm/ax/packages/go/train"
	gjagent "github.com/dosco/graphjin/agent/v4"
	"github.com/spf13/cobra"
)

func scenariosCmd() *cobra.Command {
	var file, mode, artifact string
	var port, size, budget int
	var difficulty uint32
	var support, reflection generatorFlags
	cmd := &cobra.Command{Use: "scenarios", Short: "Serve frozen training or test scenarios locally, or optimize worker instructions with GEPA", Args: cobra.NoArgs}
	cmd.Flags().StringVar(&file, "manifest", "", "JSON split manifest with frozen fixtures and task tracks")
	cmd.Flags().StringVar(&mode, "mode", "train", "train, optimize, or test")
	cmd.Flags().StringVar(&artifact, "artifact", "", "GEPA result to write during optimization or register as the gepa candidate when serving")
	cmd.Flags().IntVar(&budget, "budget", 80, "GEPA metric call budget")
	cmd.Flags().Uint32Var(&difficulty, "difficulty", 1, "starting level (fixed during optimization and testing)")
	cmd.Flags().IntVar(&port, "port", 8090, "loopback HTTP port")
	cmd.Flags().IntVar(&size, "pool", 1, "isolated worlds per fixture")
	addSupportFlags(cmd, &support)
	addGeneratorFlags(cmd, &reflection)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if mode != "train" && mode != "test" && mode != "optimize" {
			return errors.New("expected train, optimize or test")
		}
		if mode == "optimize" && (budget < 1 || artifact == "") {
			return errors.New("optimization needs --artifact and a positive --budget")
		}
		wiring, err := newEvalServeWiring(cmd, size, evalServeOptions{Step: true, Support: support})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithCancel(cmd.Context())
		defer cancel()
		set, err := loadScenarios(ctx, file, mode, size, wiring)
		if err != nil {
			return err
		}
		defer set.close()
		if difficulty == 0 || difficulty > set.max {
			return errors.New("difficulty outside fixture levels")
		}
		if mode == "optimize" {
			policy, _, err := resolveRoleModelConfig("policy", "GJ_AGENT", generatorFlags{}, false)
			if err != nil {
				return err
			}
			teacher, _, err := resolveGeneratorConfig(reflection)
			if err != nil {
				return err
			}
			client, err := gjagent.DefaultClientFactory(policy)
			if err != nil {
				return err
			}
			if wiring.support != nil {
				client = &routingClient{policy: client, support: wiring.support, supportModel: wiring.supportModel, log: os.Stderr}
			}
			ai, err := gjagent.DefaultClientFactory(teacher)
			if err != nil {
				return err
			}
			env := set.environment("optimize")
			env.Difficulty = difficulty
			result, err := gjagent.TrainingProgram().Optimize(env, map[string]any{
				"engine": ax.NewGEPA(ai, nil), "client": client, "context": ctx, "maxMetricCalls": budget, "apply": false, "bootstrap": true,
			})
			if err != nil {
				return err
			}
			data, err := json.Marshal(result)
			if err != nil {
				return err
			}
			return os.WriteFile(artifact, data, 0600)
		}
		opts := stepOptions(wiring, size, 5*time.Minute)
		if artifact != "" {
			data, err := os.ReadFile(artifact)
			if err != nil {
				return err
			}
			opts.Artifacts = map[string]any{"gepa": string(data)}
		}
		steps, err := set.stepServer(mode, difficulty, opts)
		if err != nil {
			return err
		}
		host := &http.Server{Addr: fmt.Sprintf("127.0.0.1:%d", port), ReadHeaderTimeout: 15 * time.Second, Handler: http.MaxBytesHandler(steps, 1<<20)}
		fmt.Fprintf(cmd.OutOrStdout(), "Serving %s scenarios on %s\n", mode, host.Addr)
		return serveEnvironment(ctx, host, steps)
	}
	return cmd
}

func (set *scenarioSet) stepServer(mode string, difficulty uint32, opts train.StepOptions) (*train.StepServer, error) {
	if mode != "train" && mode != "test" {
		return nil, errors.New("only train and test splits may be served")
	}
	env := set.environment(mode)
	env.Difficulty = difficulty
	opts.Split = mode
	opts.Metadata = map[string]any{"split": mode, "max_difficulty": set.max, "fixture_id": set.fingerprint(mode)}
	opts.Prepare = func(_ context.Context, ex map[string]any) (map[string]any, map[string]any, error) {
		s, err := train.ParseScenario(ex)
		if err != nil || s.Split != mode || int(s.Seed/3) >= len(set.tracks[mode]) || s.Difficulty > set.max {
			return nil, nil, errors.New("unknown scenario")
		}
		task := set.tracks[mode][s.Seed/3].levels[s.Difficulty-1]
		return ex, publicTaskMetadata(task, mode), nil
	}
	return env.StepServer(opts, set.max)
}
