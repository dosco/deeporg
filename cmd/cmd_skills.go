package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func skillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Read the coding skills bundled with DeepORG",
	}
	cmd.AddCommand(&cobra.Command{
		Use:       "show <name>",
		Short:     "Print a bundled SKILL.md without connecting to a server",
		Example:   "  deeporg skills show deeporg-deploy",
		Args:      cobra.ExactArgs(1),
		ValidArgs: installedSkills,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !slices.Contains(installedSkills, name) {
				return fmt.Errorf("unknown skill %q. Available skills are %s", name, strings.Join(installedSkills, ", "))
			}
			data, err := tmpl.ReadFile(bundledSkillPath(name))
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	})
	return cmd
}
