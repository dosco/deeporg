//go:build !js

package core

import (
	"errors"
	"strings"

	"github.com/snowflakedb/gosnowflake"
)

func isRetryableSnowflakeStatementError(err error) bool {
	var sfErr *gosnowflake.SnowflakeError
	if !errors.As(err, &sfErr) {
		return false
	}

	msg := sfErr.Message
	if msg == "" {
		msg = err.Error()
	}

	return sfErr.Number == 1007 &&
		strings.Contains(strings.ToLower(msg), "statement execution failed")
}

func snowflakeQueryID(err error) string {
	var sfErr *gosnowflake.SnowflakeError
	if errors.As(err, &sfErr) {
		return sfErr.QueryID
	}
	return ""
}
