package main

import (
	"sort"
	"testing"

	"github.com/dosco/graphjin/serv/v4"
)

// Keep the exact script command for public MCP tools such as ask_graphjin_agent.
func TestMCPCLIParity(t *testing.T) {
	serverTools := append([]string(nil), serv.MCPAllToolNames()...)
	cliTools := append([]string(nil), mcpExactToolNames()...)
	sort.Strings(serverTools)
	sort.Strings(cliTools)

	serverSet := make(map[string]bool, len(serverTools))
	for _, n := range serverTools {
		serverSet[n] = true
	}
	cliSet := make(map[string]bool, len(cliTools))
	for _, n := range cliTools {
		cliSet[n] = true
	}

	var missingFromCLI []string
	for _, n := range serverTools {
		if !cliSet[n] {
			missingFromCLI = append(missingFromCLI, n)
		}
	}
	var extraInCLI []string
	for _, n := range cliTools {
		if !serverSet[n] {
			extraInCLI = append(extraInCLI, n)
		}
	}

	if len(missingFromCLI) > 0 {
		t.Errorf("MCP tools missing CLI parity command: %v", missingFromCLI)
	}
	if len(extraInCLI) > 0 {
		t.Errorf("CLI commands without a matching MCP tool: %v", extraInCLI)
	}

	if t.Failed() {
		t.Logf("server (%d): %v", len(serverTools), serverTools)
		t.Logf("cli    (%d): %v", len(cliTools), cliTools)
	}
}
