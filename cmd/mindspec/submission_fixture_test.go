package main

import (
	"fmt"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"path/filepath"
	"strings"
	"testing"
)

// tokenBinaryIn keeps the host's retained submission token out of the child argv.
func tokenBinaryIn(t *testing.T, f *kerneltest.Fixture, dir, bin string, args ...string) ([]byte, error) {
	t.Helper()
	args = append([]string{}, args...)
	input := ""
	agent := len(args) > 0 && (args[0] == "submit" || (len(args) > 1 && args[0] == "panel" && args[1] == "submit"))
	repair := false
	for _, arg := range args {
		repair = repair || arg == "--repair"
	}
	if repair && len(args) > 1 {
		hasToken := false
		for _, arg := range args {
			hasToken = hasToken || arg == "--token"
		}
		if !hasToken && fixtureActorTokens[f][args[1]] != "" {
			args = append(args, "--token", fixtureActorTokens[f][args[1]])
		}
	}
	for _, arg := range args {
		if arg == "--answer" || arg == "--repair" {
			agent = false
		}
	}
	for i, arg := range args {
		if i+1 >= len(args) {
			continue
		}
		if agent && arg == "--lease" {
			args[i] = "--token"
			arg = "--token"
		}
		if arg == "--token" && args[i+1] != "-" {
			token := args[i+1]
			if replacement := fixtureLeaseTokens[f][token]; replacement != "" {
				token = replacement
			}
			input = token + "\n"
			args[i+1] = "-"
		}
	}
	return f.BinaryCommandInputIn(dir, input, bin, args...)
}

var testDispatchTokens = map[string]string{}

// rememberDispatch retains a checkout credential in the host test process.
func rememberDispatch(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || len(lines[1]) != 64 {
		t.Fatal("dispatch response lacks a token")
	}
	dir := lines[0]
	testDispatchTokens[dir] = lines[1]
	t.Cleanup(func() { delete(testDispatchTokens, dir) })
}
func dispatchedToken(t *testing.T, file string) string {
	t.Helper()
	path, err := filepath.Abs(file)
	if err != nil {
		t.Fatal(err)
	}
	token := testDispatchTokens[filepath.Dir(filepath.Dir(path))]
	if token == "" {
		t.Fatal("fixture host retained no dispatch credential")
	}
	return token
}

var fixtureLeaseTokens = map[*kerneltest.Fixture]map[string]string{}
var fixtureActorTokens = map[*kerneltest.Fixture]map[string]string{}

// leaseFixtureActor models the host retaining the lease and dispatch credentials.
func leaseFixtureActor(t *testing.T, f *kerneltest.Fixture, options kernel.LeaseOptions, deps kernel.LeaseDeps) (kernel.LeaseResult, error) {
	t.Helper()
	result, err := kernel.Lease(f.State(), options, deps)
	if err != nil || result.Token == "" {
		return result, err
	}
	if fixtureLeaseTokens[f] == nil {
		fixtureLeaseTokens[f], fixtureActorTokens[f] = map[string]string{}, map[string]string{}
		t.Cleanup(func() { delete(fixtureLeaseTokens, f); delete(fixtureActorTokens, f) })
	}
	row := f.State().Records[options.Step]
	tuple, _, _ := row.Tuple()
	if tuple.Kind == "review-slot" {
		if path, err := kernel.SlotVerdictPath(f.State(), options.Step); err == nil {
			result.SubmissionToken = paneltest.Dispatch(t, filepath.Dir(filepath.Join(f.Root, path)), fmt.Sprintf("R%d", tuple.Slot), options.Step, result.Lease.Generation)
		}
	}
	fixtureLeaseTokens[f][result.Token] = result.SubmissionToken
	fixtureActorTokens[f][options.Step] = result.SubmissionToken
	return result, nil
}
