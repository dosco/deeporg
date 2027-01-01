package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestShowBundledDeploymentSkill(t *testing.T) {
	// A deployment guide must be available before server setup.
	t.Setenv(startSecretKeyEnv, "")
	t.Setenv(startStoreEnv, "")
	cmd := newRootCmd()
	cmd.SetArgs([]string{"skills", "show", "deeporg-deploy"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("tmpl/skills/deeporg-deploy/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Fatal("the CLI did not print the copy of the skill from the source tree")
	}
}

func TestShowRejectsUnknownSkill(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetArgs([]string{"skills", "show", "../deeporg-deploy"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(t.Context())
	if err == nil || !strings.Contains(err.Error(), "unknown skill") {
		t.Fatalf("show returned %v", err)
	}
}
