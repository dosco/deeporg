package agent

import (
	ax "github.com/ax-llm/ax/packages/go"
)

// functionRecord is one function as a plain record, with Ax's result policy
// for it: "inspect" ends the block so the result is read on a fresh turn,
// "data" lets the code that follows the call run.
//
// Ax runs a typed Tool through a path that ends the whole run when its
// handler returns an error; a record's error is returned to the model's code,
// and the run goes on.
func functionRecord(tool ax.Tool, handler func(map[string]ax.Value) (ax.Value, error), policy string) ax.Value {
	return map[string]ax.Value{
		"name":         tool.Name,
		"description":  tool.Description,
		"parameters":   tool.Schema(),
		"handler":      handler,
		"resultPolicy": policy,
	}
}

// WithResultFeedback is kept so existing callers still compile. It has no
// effect: the data agent always runs one program per block.
//
// Deprecated: there is nothing to set.
func WithResultFeedback(mode string) Option {
	return func(*Agent) {}
}
