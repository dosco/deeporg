package tests_test

import (
	"context"
	"fmt"
	"strings"

	"github.com/dosco/graphjin/core/v4"
)

func sourceModeIntegrationUserContext() context.Context {
	ctx := context.WithValue(context.Background(), core.UserIDKey, "integration-user")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]interface{}{"account_id": "integration-account", "user_id": "integration-user"})
	ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{"user"})
	return ctx
}

func sourceModeIntegrationAdminContext() context.Context {
	ctx := context.WithValue(context.Background(), core.UserIDKey, "integration-admin")
	ctx = context.WithValue(ctx, core.IdentityVarsKey, map[string]interface{}{"account_id": "integration-admin-account", "user_id": "integration-admin"})
	ctx = context.WithValue(ctx, core.IdentityRolesKey, []string{"admin"})
	return ctx
}

// addCompilerRule injects the runtime policy representation for compiler
// tests of presets and limits that cannot be expressed as column grants.
func addCompilerRule(c *core.Config, role, name string, rule any) error {
	table := core.RoleTable{Name: name, Generated: true}
	if schema, local, ok := strings.Cut(name, "."); ok {
		table.Schema, table.Name = schema, local
	}
	switch v := rule.(type) {
	case core.Query:
		table.Query = &v
	case core.Insert:
		table.Insert = &v
	default:
		return fmt.Errorf("unsupported compiler test rule %T", rule)
	}
	for i := range c.Roles {
		if c.Roles[i].Name == role {
			c.Roles[i].Tables = append(c.Roles[i].Tables, table)
			return nil
		}
	}
	c.Roles = append(c.Roles, core.Role{Name: role, Tables: []core.RoleTable{table}})
	return nil
}
