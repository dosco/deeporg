package serv

import (
	"context"
	"errors"
	"strings"
)

// Configuration is changed only by an admin's own action: the console's admin
// pages, the deeporg CLI on the server, or the config files. It is never
// changed through an agent, whatever the role it runs as. The built-in agent
// (the lead, its data agents, a routine, an approval it proposed) and an MCP
// client on a deployed server act for someone, and a turn started by an admin
// must not carry the admin's power over sources, access, roles, the model or
// the MCP settings.
//
// A request an agent makes is marked on its context. The gj_config writes
// refuse a marked request, so the rule holds at the server whatever the
// agent's prompt, skills or capability profile say. Reading the redacted
// config stays as it was: admin-only, with secrets never shown.

type agentCallerKey struct{}

// withAgentCaller marks ctx as a request an agent makes.
func withAgentCaller(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if isAgentCaller(ctx) {
		return ctx
	}
	return context.WithValue(ctx, agentCallerKey{}, true)
}

// isAgentCaller reports whether ctx belongs to a request an agent makes.
func isAgentCaller(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	marked, _ := ctx.Value(agentCallerKey{}).(bool)
	return marked
}

// errAgentConfigChange is the refusal an agent gets for a configuration
// change. It says "blocked", so the agent reads it as a policy decision to
// report, not an error to retry.
var errAgentConfigChange = errors.New("configuration changes are blocked for agents, admins included: " +
	"an admin makes them from the console's admin pages, the deeporg CLI on the server, or the config files")

// mcpCallerIsAgent reports whether an MCP client on this server is treated
// as an agent. On a deployed server (agentic or prod) it always is: it acts
// for whoever connected it. In dev mode the client is the developer's own
// tool editing their own project's dev.yml, as an editor would, so the dev
// config tools keep working there.
func mcpCallerIsAgent(conf *Config) bool {
	return effectiveMode(conf) != modeDev
}

// configWriteAction reports whether a capability action changes configuration.
func configWriteAction(action string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(action)), "gj_config.")
}

// withoutConfigWrites drops every configuration-changing action from a
// capability profile's actions.
func withoutConfigWrites(actions []string) []string {
	if len(actions) == 0 {
		return actions
	}
	out := make([]string, 0, len(actions))
	for _, action := range actions {
		if !configWriteAction(action) {
			out = append(out, action)
		}
	}
	return out
}
