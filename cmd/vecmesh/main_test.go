package main

import (
	"bytes"
	"flag"
	"strings"
	"testing"

	"github.com/codic-yeeshu/vecmesh/internal/config"
)

func TestParseFlagsFlexible(t *testing.T) {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	role := fs.String("role", "", "")
	branch := fs.String("branch", "main", "")
	full := fs.Bool("full", false, "")

	err := parseFlagsFlexible(fs, []string{"/tmp/repo", "--role", "Go API", "--full", "--branch=develop"})
	if err != nil {
		t.Fatalf("parseFlagsFlexible: %v", err)
	}
	if fs.NArg() != 1 || fs.Arg(0) != "/tmp/repo" || *role != "Go API" || *branch != "develop" || !*full {
		t.Fatalf("unexpected parse result: args=%v role=%q branch=%q full=%v", fs.Args(), *role, *branch, *full)
	}
}

func TestWriteSetupGuide(t *testing.T) {
	home := t.TempDir()
	if _, err := config.InitWorkspace(home, "acme"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEMINI_API_KEY", "super-secret-do-not-print")

	var buf bytes.Buffer
	if err := writeSetupGuide(&buf, home, "/usr/local/bin/vecmesh", ""); err != nil {
		t.Fatalf("writeSetupGuide: %v", err)
	}
	out := buf.String()

	if strings.Contains(out, "super-secret-do-not-print") {
		t.Fatal("setup guide leaked raw GEMINI_API_KEY")
	}
	for _, want := range []string{
		"/usr/local/bin/vecmesh",
		"acme (0 repos)",
		"GEMINI_API_KEY=configured",
		`"args": ["mcp"]`,
		`"args": ["mcp", "--workspace", "acme"]`,
		"use_default_workspace",
		"Multi-protocol mesh links are additive",
		"get_feature returns BOTH",
		"STALE ON DISK",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected setup guide to contain %q, got:\n%s", want, out)
		}
	}
}
