package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

type promptIO struct {
	in  *bufio.Reader
	out io.Writer
}

func newPromptIO(in io.Reader, out io.Writer) *promptIO {
	return &promptIO{
		in:  bufio.NewReader(in),
		out: out,
	}
}

func promptConfirm(pio *promptIO, prompt string, defaultYes bool) (bool, error) {
	defaultLabel := "y/N"
	if defaultYes {
		defaultLabel = "Y/n"
	}

	fmt.Fprintf(pio.out, "%s [%s]: ", prompt, defaultLabel)
	line, err := pio.in.ReadString('\n')
	if err != nil {
		return false, err
	}
	line = strings.ToLower(strings.TrimSpace(line))
	if line == "" {
		return defaultYes, nil
	}
	return line == "y" || line == "yes", nil
}

func isInteractiveTTY() bool {
	si, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	so, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return (si.Mode()&os.ModeCharDevice) != 0 && (so.Mode()&os.ModeCharDevice) != 0
}
