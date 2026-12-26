package agent

import (
	"fmt"
	"strings"
)

// Structured-output modes are Ax deployment-profile vocabulary, not GraphJin
// invention. Ax resolves the requested mode against the profile's and model's
// declared capabilities and fails before transport when an explicit mode is
// unsupported, so GraphJin only has to carry the operator's choice through.
const (
	// StructuredOutputAuto lets the deployment profile and its model rules
	// pick the mechanism Ax has verified for that pairing. This is the default
	// and the right answer for almost every deployment.
	StructuredOutputAuto = "auto"
	// StructuredOutputNative requests native JSON Schema decoding.
	StructuredOutputNative = "native"
	// StructuredOutputFunction requests a synthetic function call.
	StructuredOutputFunction = "function"
	// StructuredOutputJSONObject requests a JSON object without strict schema
	// decoding.
	StructuredOutputJSONObject = "json_object"
)

// EffectiveStructuredOutputMode uses Ax's default when the setting is omitted.
func EffectiveStructuredOutputMode(mode string) string {
	if normalized := strings.ToLower(strings.TrimSpace(mode)); normalized != "" {
		return normalized
	}
	return defaultStructuredOutputMode
}

// ValidateStructuredOutputMode rejects modes Ax does not define. Ax itself
// rejects a mode the deployment cannot serve; this only catches typos before a
// run starts.
func ValidateStructuredOutputMode(mode string) error {
	switch EffectiveStructuredOutputMode(mode) {
	case StructuredOutputAuto, StructuredOutputNative, StructuredOutputFunction, StructuredOutputJSONObject:
		return nil
	default:
		return fmt.Errorf("agent.structured_output_mode must be one of %s, %s, %s, %s",
			StructuredOutputAuto, StructuredOutputNative, StructuredOutputFunction, StructuredOutputJSONObject)
	}
}
