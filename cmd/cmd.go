package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"

	"github.com/dosco/graphjin/serv/v4"

	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

var (
	// These variables are set using -ldflags
	version string
	commit  string
	date    string
)

var (
	log   *zap.SugaredLogger
	db    *sql.DB
	conf  *serv.Config
	cpath string
)

// Cmd is the entry point for the CLI
func Cmd() {
	log = newLogger(false).Sugar()

	// What this binary was built to be, before anything reads a flag or an
	// argument: an environment image supplies its own subcommand and defaults.
	if err := applyImageRole(); err != nil {
		log.Fatalf("%s", err)
	}

	if err := newRootCmd().Execute(); err != nil {
		var exitErr *evalExitError
		if errors.As(err, &exitErr) {
			fmt.Fprintln(os.Stderr, exitErr.Err)
			os.Exit(exitErr.Code)
		}
		log.Fatalf("%s", err)
	}
}

// newRootCmd builds the CLI command tree. Cmd executes it; tests parse
// generated command lines against it so a command the CLI prints for an
// operator to retype is checked against the flags the binary really exposes.
func newRootCmd() *cobra.Command {
	cobra.EnableCommandSorting = false
	rootCmd := &cobra.Command{
		Use:   "deeporg",
		Short: BuildDetails(),
		// Running deeporg with nothing after it starts the server, the same
		// as `deeporg serve`.
		Args: cobra.NoArgs,
		Run:  cmdServ,
	}

	rootCmd.PersistentFlags().StringVar(&cpath,
		"path", ".", "path to demo data or evaluation assets")

	rootCmd.AddGroup(
		&cobra.Group{ID: "server", Title: "Server and administration:"},
		&cobra.Group{ID: "automation", Title: "Automation and guides:"},
		&cobra.Group{ID: "developer", Title: "Developer tools:"},
	)
	for _, cmd := range []*cobra.Command{servCmd(), tickCmd(), configCmd(), resetPasswordCmd(), versionCmd()} {
		cmd.GroupID = "server"
		rootCmd.AddCommand(cmd)
	}
	for _, cmd := range []*cobra.Command{cliCmd(), skillsCmd()} {
		cmd.GroupID = "automation"
		rootCmd.AddCommand(cmd)
	}
	for _, cmd := range []*cobra.Command{evalCmd(), envCmd()} {
		cmd.GroupID = "developer"
		rootCmd.AddCommand(cmd)
	}
	rootCmd.AddCommand(mcpCmd(), sampleDataCmd())

	return rootCmd
}

// newLogger creates a new logger
func newLogger(json bool) *zap.Logger {
	return newLoggerWithOutput(json, os.Stdout)
}

// newLoggerWithOutput creates a new logger with a custom output
func newLoggerWithOutput(json bool, output zapcore.WriteSyncer) *zap.Logger {
	econf := zapcore.EncoderConfig{
		MessageKey:     "msg",
		LevelKey:       "level",
		NameKey:        "logger",
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.StringDurationEncoder,
	}

	var core zapcore.Core

	if json {
		core = zapcore.NewCore(zapcore.NewJSONEncoder(econf), output, zap.DebugLevel)
	} else {
		econf.EncodeLevel = zapcore.CapitalColorLevelEncoder
		core = zapcore.NewCore(zapcore.NewConsoleEncoder(econf), output, zap.DebugLevel)
	}
	return zap.New(core)
}
