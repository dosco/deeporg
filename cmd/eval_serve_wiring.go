package main

import (
	"fmt"
	"os"

	ax "github.com/ax-llm/ax/packages/go"
	gjagent "github.com/dosco/graphjin/agent/v4"
	gjeval "github.com/dosco/graphjin/agent/v4/eval"
	"github.com/spf13/cobra"
)

type evalServeOptions struct {
	Support  generatorFlags
	Step     bool
	External bool
}

type evalServeWiring struct {
	envFor       func(worker int) evalEnvironment
	supportModel string
	support      ax.AIClient
	features     map[string]ax.Value
	recorders    []*mcpToolRecorder
}

func newEvalServeWiring(cmd *cobra.Command, size int, opts evalServeOptions) (*evalServeWiring, error) {
	wiring := &evalServeWiring{}

	// The support model, when there is one, is built once and shared: it is a
	// fixed model answering the same stages in every world, so per-world copies
	// would only multiply connections.
	var support *gjagent.Config
	if supportModelRequested(opts.Support) {
		config, label, err := resolveSupportConfig(opts.Support)
		if err != nil {
			return nil, err
		}
		support = &config
		fmt.Fprintf(cmd.OutOrStdout(),
			"Distiller and responder stages served by %s; the policy answers the executor.\n", label)
	}

	if opts.Step && support != nil {
		client, err := gjagent.DefaultClientFactory(*support)
		if err != nil {
			return nil, fmt.Errorf("support model: %w", err)
		}
		wiring.supportModel = support.Model
		wiring.support = client
		if provider, ok := client.(interface {
			GetFeatures(string) map[string]ax.Value
		}); ok {
			wiring.features = provider.GetFeatures(support.Model)
		}
	}
	if opts.External {
		for worker := 0; worker < size; worker++ {
			wiring.recorders = append(wiring.recorders, newMCPToolRecorder())
		}
	}

	wiring.envFor = func(worker int) evalEnvironment {
		env := evalEnvironment{StatusOut: os.Stderr}
		switch {
		case opts.Step:
			// A request without a training context must never fall back to a paid provider.
			env.ClientFactory = func(gjagent.Config) (ax.AIClient, error) {
				return nil, fmt.Errorf("step world requires an Ax training run")
			}
		case support != nil:
			env.ClientFactory = newStageRoutingFactory(*support, os.Stderr)
		}
		if worker < len(wiring.recorders) {
			recorder := wiring.recorders[worker]
			env.MCPRecorder = recorder.record
		}
		return env
	}
	return wiring, nil
}

func (w *evalServeWiring) attachRecorders(pool *evalInstancePool) map[gjeval.Instance]*mcpToolRecorder {
	if len(w.recorders) == 0 {
		return nil
	}
	byInstance := map[gjeval.Instance]*mcpToolRecorder{}
	for index, instance := range pool.instances {
		if index < len(w.recorders) {
			byInstance[instance] = w.recorders[index]
		}
	}
	return byInstance
}
