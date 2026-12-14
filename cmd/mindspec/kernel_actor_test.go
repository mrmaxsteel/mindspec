package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/testroot"
)

func actorCmdGit(t *testing.T, f *kerneltest.Fixture, args ...string) string {
	t.Helper()
	data, err := f.Command("git", args...)
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, data)
	}
	return strings.TrimSpace(string(data))
}

var actorCmdTemplate struct {
	sync.Once
	image *kerneltest.Template
	step  string
}

func actorCmdFixture(t *testing.T, options ...kerneltest.Option) (*kerneltest.Fixture, string) {
	t.Helper()
	if len(options) != 0 {
		return buildActorCmdFixture(t, options...)
	}
	actorCmdTemplate.Do(func() {
		f, step := buildActorCmdFixture(t)
		actorCmdTemplate.image, actorCmdTemplate.step = kerneltest.Capture(f), step
	})
	return actorCmdTemplate.image.New(t), actorCmdTemplate.step
}

func buildActorCmdFixture(t *testing.T, options ...kerneltest.Option) (*kerneltest.Fixture, string) {
	t.Helper()
	f := kerneltest.Enrolled(t, append(options, kerneltest.WithFake(false))...)
	actorCmdGit(t, f, "branch", "spec/"+f.SpecID)
	actorCmdGit(t, f, "branch", "bead/"+f.Items[0])
	id := f.Items[0] + ".impl.a1"
	f.Create(id, f.Items[0])
	return f, id
}
func actorCmdStore(t *testing.T, f *kerneltest.Fixture) string {
	t.Helper()
	dir := t.TempDir()
	statePath := filepath.Join(dir, "store.json")
	data, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Must(os.WriteFile(statePath, data, 0600))
	f.Must(os.Symlink(fakeBDBinary(t), filepath.Join(dir, "bd")))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MINDSPEC_TEST_FAKE_BD", "1")
	t.Setenv("MINDSPEC_TEST_FAKE_STORE", statePath)
	return statePath
}
func actorCmdRead(t *testing.T, path string, id string) kernel.Record {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var rows map[string]kernel.Record
	if err = json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Key() == id {
			return r
		}
	}
	t.Fatal("missing row")
	return kernel.Record{}
}
func actorCmdRun(t *testing.T, f *kerneltest.Fixture, bin string, args ...string) (string, int) {
	t.Helper()
	out, err := tokenBinaryIn(t, f, f.Root, bin, args...)
	if err == nil {
		return string(out), 0
	}
	var code *exec.ExitError
	if !errors.As(err, &code) {
		t.Fatalf("binary failed to start: %v", err)
	}
	return string(out) + err.Error(), code.ExitCode()
}
func TestS134LeaseCmd_GenerationAndTakeRecovery(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, _ := actorCmdFixture(t)
	gate := f.Items[0] + ".review"
	id := gate + ".r1.R1"
	f.Create(id, gate)
	store := actorCmdStore(t, f)
	out, code := actorCmdRun(t, f, bin, "lease", id)
	lines := strings.Fields(out)
	if code != 0 || len(lines) != 3 || lines[0] != "generation" || lines[1] != "1" || lines[2] == "" {
		t.Fatalf("first lease: %d %s", code, out)
	}
	token := lines[2]
	row := actorCmdRead(t, store, id)
	lease, _, err := kernel.Decode[kernel.LeaseRecord](row.Metadata, kernel.KeyLease)
	f.Must(err)
	raw, err := json.Marshal(row)
	f.Must(err)
	if lease.Generation != 1 || lease.TokenHash != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(token))) || strings.Contains(string(raw), token) {
		t.Fatal("binary did not store fenced lease")
	}
	before, err := os.ReadFile(store)
	f.Must(err)
	out, code = actorCmdRun(t, f, bin, "lease", id)
	if code == 0 || !strings.Contains(out, "lease --take") {
		t.Fatalf("live lease: %d %s", code, out)
	}
	after, err := os.ReadFile(store)
	f.Must(err)
	if string(before) != string(after) {
		t.Fatal("live refusal wrote")
	}
	for _, test := range []struct {
		name   string
		offset time.Duration
		live   bool
	}{
		{"live", time.Hour, true},
		{"near expiry", 5 * time.Minute, true},
		{"expired", -5 * time.Minute, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			// The binary uses the real clock. Allow five minutes for each boundary case.
			lease.Expires = time.Now().UTC().Add(test.offset)
			row.Metadata[kernel.KeyLease] = lease
			var rows map[string]kernel.Record
			f.Must(json.Unmarshal(after, &rows))
			rows[row.ID] = row
			data, err := json.Marshal(rows)
			f.Must(err)
			f.Must(os.WriteFile(store, data, 0600))
			out, code := actorCmdRun(t, f, bin, "lease", id)
			if test.live {
				if code == 0 || !strings.Contains(out, "lease --take") {
					t.Fatalf("live expiry: %d %s", code, out)
				}
			} else if code != 0 || !strings.Contains(out, "generation 2") || strings.Contains(out, token) {
				t.Fatalf("expiry: %d %s", code, out)
			}
		})
	}
}
func TestS134SubmitCmd_ImplementAndHalt(t *testing.T) {
	bin := buildMindspecBinary(t)
	t.Run("implement", func(t *testing.T) {
		f, id := actorCmdFixture(t)
		lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }})
		f.Must(err)
		f.Must(os.WriteFile(filepath.Join(f.Root, "proof.json"), []byte("{}"), 0644))
		actorCmdGit(t, f, "add", "proof.json")
		actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "implementation")
		commit := actorCmdGit(t, f, "rev-parse", "HEAD")
		actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+f.Items[0], commit)
		store := actorCmdStore(t, f)
		out, code := actorCmdRun(t, f, bin, "submit", id, "--token", lease.SubmissionToken, "--commit", commit)
		if code != 0 {
			t.Fatalf("submit: %d %s", code, out)
		}
		row := actorCmdRead(t, store, id)
		receipt, ok, err := kernel.Decode[kernel.Receipt](row.Metadata, kernel.KeyClose)
		f.Must(err)
		if row.Status != "closed" || !ok || receipt.Kind != "passed" || receipt.Commit != commit || receipt.Blob != actorCmdGit(t, f, "rev-parse", commit+":proof.json") {
			t.Fatalf("binary receipt/close missing: %+v", row)
		}
		before, err := os.ReadFile(store)
		f.Must(err)
		out, code = actorCmdRun(t, f, bin, "submit", id, "--token", lease.SubmissionToken, "--commit", commit)
		after, err := os.ReadFile(store)
		f.Must(err)
		if code != 0 || string(before) != string(after) {
			t.Fatalf("binary retry: %d %s", code, out)
		}
	})
	t.Run("halt", func(t *testing.T) {
		f, id := actorCmdFixture(t)
		lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{EnsureWorktree: func(string, string, string) (string, error) { return f.Root, nil }})
		f.Must(err)
		d := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix", "halt")
		store := actorCmdStore(t, f)
		for i := 0; i < 2; i++ {
			out, code := actorCmdRun(t, f, bin, "submit", d, "--answer", "halt")
			if strings.Contains(out, "Usage:") || strings.Contains(out, "Error:") {
				t.Errorf("halt printed a failure: %s", out)
			}
			if code != 4 || !strings.Contains(out, `"status":"halted"`) || !strings.Contains(out, "spec is halted by "+d) {
				t.Fatalf("halt exit: %d %s", code, out)
			}
			row := actorCmdRead(t, store, d)
			receipt, _, err := kernel.Decode[kernel.Receipt](row.Metadata, kernel.KeyClose)
			f.Must(err)
			if row.Status != "closed" || receipt.Answer == nil || receipt.Answer.Option != "halt" {
				t.Fatalf("halt receipt/close missing: %+v", row)
			}
		}
		out, code := actorCmdRun(t, f, bin, "panel", "create", f.Items[0], "--spec", f.SpecID)
		panelWant := fmt.Sprintf("spec is halted by %s\nrecovery: mindspec next-action\n", d)
		if code == 0 || !strings.Contains(out, panelWant) || strings.Count(out, "recovery:") != 1 || strings.Contains(out, `\n`) || strings.Contains(out, "correct the panel arguments") {
			t.Fatalf("halted panel recovery: %d %s", code, out)
		}
		out, code = actorCmdRun(t, f, bin, "submit", f.Items[0]+".impl.a1", "--token", lease.SubmissionToken, "--commit", strings.Repeat("a", 40))
		want := fmt.Sprintf("spec is halted by %s (%s)\nrecovery: mindspec next-action %s\n", d, f.SpecID, f.SpecID)
		if code == 0 || !strings.Contains(out, want) || strings.Count(out, "recovery:") != 1 || strings.Contains(out, `\n`) {
			t.Fatalf("halted submit recovery: %d %q, want %q", code, out, want)
		}
	})
}

var fakeBDBuild struct {
	sync.Once
	data []byte
	err  error
}

// fakeBDBinary keeps the helper bytes for the lifetime of the test process.
// Each fixture gets a binary with its own temporary directory lifetime.
func fakeBDBinary(t *testing.T) string {
	t.Helper()
	fakeBDBuild.Do(func() {
		path := filepath.Join(t.TempDir(), "bd")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-race=false", "-o", path, "./internal/next/kernel/kerneltest/fakebd")
		cmd.Dir = testroot.Root(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeBDBuild.err = fmt.Errorf("build fake bd: %w: %s", err, out)
			return
		}
		fakeBDBuild.data, fakeBDBuild.err = os.ReadFile(path)
	})
	if fakeBDBuild.err != nil {
		t.Fatal(fakeBDBuild.err)
	}
	path := filepath.Join(t.TempDir(), "bd")
	if err := os.WriteFile(path, fakeBDBuild.data, 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A lease refusal ends with exactly one recovery line, and no usage block
// follows it.
func TestS134LeaseCmd_RefusalEndsWithRecovery(t *testing.T) {
	bin := buildMindspecBinary(t)
	f, _ := actorCmdFixture(t)
	actorCmdStore(t, f)
	for _, args := range [][]string{{"lease", f.Items[0]}, {"lease", "not-a-step"}} {
		out, code := actorCmdRun(t, f, bin, args...)
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		// actorCmdRun appends the exit status after the output.
		if code == 0 || len(lines) < 2 {
			t.Fatalf("%v: want a refusal, got %d %q", args, code, out)
		}
		lines = lines[:len(lines)-1]
		count := 0
		for _, line := range lines {
			if strings.HasPrefix(line, "recovery:") {
				count++
			}
		}
		if count != 1 || !strings.HasPrefix(lines[len(lines)-1], "recovery:") || strings.Contains(out, "Usage:") {
			t.Fatalf("%v: want one recovery line, last, and no usage block:\n%s", args, out)
		}
	}
}
