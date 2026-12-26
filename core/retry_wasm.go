//go:build js && wasm

package core

// The JS adapter only supplies MySQL and Postgres connections.
func isRetryableSnowflakeStatementError(error) bool { return false }
func snowflakeQueryID(error) string                 { return "" }
