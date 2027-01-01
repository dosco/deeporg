package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dosco/graphjin/serv/v4"
	"github.com/spf13/cobra"
)

func tickCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tick",
		Short: "Run due work once using the DeepORG installation store",
		Long:  "Run one scheduler pass without starting an HTTP server. Use the same DEEPORG_STORE and DEEPORG_SECRET_KEY as deeporg serve. See https://deeporg.io/configure/environment-production/#external-scheduling.",
		Args:  cobra.NoArgs,
		RunE:  runTick,
	}
}

func runTick(cmd *cobra.Command, _ []string) error {
	if cmd.Flags().Changed("path") {
		return errors.New("--path is for demo data and evaluations only. Use DEEPORG_STORE")
	}
	start, err := loadStartConfig()
	if err != nil {
		return err
	}
	conf, err := loadStartFlowConfig(start)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	fired, err := serv.RunSchedulerTick(ctx, conf, serv.OptionSetMinLogLevel(startLogLevel(start)))
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Scheduler tick completed. Fired %d scheduled watch event(s).\n", fired)
	return nil
}
