package main

import (
	"embed"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

//go:embed tmpl/skills
var bundledSkillFiles embed.FS

var bundledSkills = []string{"graphjin-eval", "graphjin-env", "graphjin-core", "deeporg-deploy"}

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
		ValidArgs: bundledSkills,
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if !slices.Contains(bundledSkills, name) {
				return fmt.Errorf("unknown skill %q. Available skills are %s", name, strings.Join(bundledSkills, ", "))
			}
			data, err := bundledSkillFiles.ReadFile("tmpl/skills/" + name + "/SKILL.md")
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	})
	return cmd
}
