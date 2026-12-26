package agent

import (
	"fmt"
	"os"
	"strings"
)

// KeySource returns the provider key's environment variable name.
func (c Config) KeySource() string { return c.withDefaults().APIKeyEnv }

// ResolveAPIKey reads the current credential whenever a client is built.
func (c Config) ResolveAPIKey() (string, error) {
	c = c.withDefaults()
	key := strings.TrimSpace(os.Getenv(c.APIKeyEnv))
	if key == "" {
		return "", fmt.Errorf("%w: set %s", ErrMissingAPIKey, c.APIKeyEnv)
	}
	return key, nil
}

// APIKeyConfigured reports whether ResolveAPIKey would currently succeed.
func (c Config) APIKeyConfigured() bool {
	_, err := c.ResolveAPIKey()
	return err == nil
}
