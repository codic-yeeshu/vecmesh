package main

import (
	"flag"
	"testing"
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
