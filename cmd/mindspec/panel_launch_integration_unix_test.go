//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/panellaunch"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/spf13/cobra"
)

type launchFixture struct {
	slotFixture
	script string
	v      panel.VerdictV2
}

func newLaunchFixture(t *testing.T) launchFixture {
	t.Helper()
	for _, name := range []string{"slot", "all", "fixer", "prune", "dispatch", "replace", "spec"} {
		flag := panelCheckoutCmd.Flags().Lookup(name)
		_ = flag.Value.Set(flag.DefValue)
		flag.Changed = false
	}
	f := newCheckoutFixture(t, ".mindspec-scratch")
	f.dir = filepath.Join(f.root, "review", "run")
	in := panel.CreateInput{Target: "main", Gate: "adhoc", Round: 1, ReviewedHeadSHA: f.p.ReviewedHeadSHA, SubjectDigest: f.p.SubjectDigest, Roster: []panel.RosterSlot{{Slot: "R1", Family: "a", Model: "m", Lens: "adversarial"}, {Slot: "R2", Family: "harness", Model: "m", Lens: "adversarial"}}}
	if err := panel.Create(f.dir, in); err != nil {
		t.Fatal(err)
	}
	slotWrite(t, filepath.Join(f.dir, "BRIEF.md"), "Review this fixture.\n")
	res, err := panel.Tally(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	f.p = *res.Panel
	v := paneltest.Verdict("APPROVE")
	v.ReviewedSHA = f.p.ReviewedHeadSHA
	fake := filepath.Join(f.root, "fake.sh")
	l := launchFixture{f, fake, v}
	l.configure(t, "stdout", "", "")
	l.runner(t, "", 0)
	other := v
	other.Slot = "R2"
	if _, err := panel.Submit(panel.SubmitTarget{Token: paneltest.Dispatch(t, f.dir, "R2", "", 0), Dir: f.dir, Panel: "run", Slot: "R2", Round: 1}, paneltest.Bytes(t, other), paneltest.Resolve); err != nil {
		t.Fatal(err)
	}
	return l
}
func (f launchFixture) layout(t *testing.T) panel.SlotLayout {
	t.Helper()
	l, e := panel.NewSlotLayout(f.root, f.isolation, "", "run", 1, "R1")
	if e != nil {
		t.Fatal(e)
	}
	return l
}

func TestPanelCheckout_PruneTerminalSafeAttemptPath(t *testing.T) {
	f := newLaunchFixture(t)
	oldRoot := f.root
	newRoot := oldRoot + "-hostile\x1bc\nrecovery: printf INJECTED"
	if err := os.Rename(oldRoot, newRoot); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Rename(newRoot, oldRoot); err != nil {
			t.Error(err)
		}
		if err := os.Chdir(oldRoot); err != nil {
			t.Error(err)
		}
	}()
	f.root = newRoot
	f.dir = filepath.Join(newRoot, "review", "run")
	f.script = filepath.Join(newRoot, "fake.sh")
	if err := os.Chdir(newRoot); err != nil {
		t.Fatal(err)
	}
	config.ResetCache()
	f.configure(t, "stdout", "", "")
	f.runner(t, "", 0)
	layout := f.layout(t)
	attempt := layout.AttemptDir(1)
	if err := os.MkdirAll(attempt, 0o700); err != nil {
		t.Fatal(err)
	}
	runLock, err := panel.AcquireSlotLock(filepath.Join(attempt, "run.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer runLock.Release()
	if _, err := os.Stat(filepath.Join(attempt, "pgid")); !os.IsNotExist(err) {
		t.Fatalf("prerequisite: attempt must have no pgid: %v", err)
	}
	out, err := runPanelVerbCmd("checkout", "run", "--prune", "--slot", "R1")
	if err == nil || !strings.Contains(err.Error(), "cannot stop attempt") || !strings.Contains(out, "cannot stop attempt") {
		t.Fatalf("missing held-attempt refusal: output=%q error=%v", out, err)
	}
	for _, text := range []string{out, err.Error()} {
		if !strings.Contains(text, termsafe.EscapeRecovery("cannot stop attempt "+attempt)) || !strings.Contains(text, "\nrecovery: inspect the attempt directory and its live supervisor") {
			t.Errorf("missing safe path or recovery: %q", text)
		}
		if strings.Contains(text, "\x1b") || strings.Contains(text, "\nrecovery: printf INJECTED") {
			t.Errorf("attempt error contains terminal controls or a forged recovery line: %q", text)
		}
	}
}

func TestPanelCheckout_PruneTerminalSafePgid(t *testing.T) {
	for _, kind := range []string{"symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			f := newLaunchFixture(t)
			oldRoot := f.root
			newRoot := oldRoot + "-hostile\x1bc\nrecovery: printf INJECTED"
			if err := os.Rename(oldRoot, newRoot); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Rename(newRoot, oldRoot); err != nil {
					t.Error(err)
				}
				if err := os.Chdir(oldRoot); err != nil {
					t.Error(err)
				}
			}()
			f.root = newRoot
			f.dir = filepath.Join(newRoot, "review", "run")
			f.script = filepath.Join(newRoot, "fake.sh")
			if err := os.Chdir(newRoot); err != nil {
				t.Fatal(err)
			}
			config.ResetCache()
			f.configure(t, "stdout", "", "")
			f.runner(t, "", 0)
			layout := f.layout(t)
			attempt := layout.AttemptDir(1)
			if err := os.MkdirAll(attempt, 0o700); err != nil {
				t.Fatal(err)
			}
			pgid := filepath.Join(attempt, "pgid")
			if kind == "symlink" {
				if err := os.Symlink(f.script, pgid); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(pgid, 0o700); err != nil {
				t.Fatal(err)
			}
			if events := f.events(t); len(events) != 0 {
				t.Fatalf("prerequisite: attempt must be unregistered: %+v", events)
			}
			out, err := runPanelVerbCmd("checkout", "run", "--prune", "--slot", "R1")
			if err == nil || !strings.Contains(err.Error(), "pgid") || !strings.Contains(out, "pgid") {
				t.Fatalf("missing unsafe pgid refusal: output=%q error=%v", out, err)
			}
			for _, text := range []string{out, err.Error()} {
				if strings.Contains(text, "\x1b") || strings.Contains(text, "\nrecovery: printf INJECTED") {
					t.Errorf("pgid error contains terminal controls or a forged recovery line: %q", text)
				}
				const recovery = "\nrecovery: inspect the attempt directory and its live supervisor"
				if strings.Count(text, "\nrecovery:") != 1 || !strings.HasSuffix(strings.TrimSuffix(text, "\n"), recovery) {
					t.Errorf("pgid error must end with exactly one real recovery line: %q", text)
				}
			}
		})
	}
}

func (f launchFixture) configure(t *testing.T, output, quota, to string) {
	t.Helper()
	r := config.Runner{Family: "a", Kind: "process", ToolAttach: "codex", Argv: []string{f.script}, Prompt: "stdin", Output: output, OnQuota: to}
	if output == "file" {
		r.Prompt = "file"
		r.Argv = append(r.Argv, "{prompt_file}")
	}
	if quota != "" {
		r.QuotaSignals = []string{quota}
	}
	runners := []config.Runner{r}
	if to != "" {
		runners = append(runners, config.Runner{Family: to, Kind: "harness"})
	}
	raw, e := json.Marshal(map[string]interface{}{"panel": map[string]interface{}{"runners": runners}})
	if e != nil {
		t.Fatal(e)
	}
	slotWrite(t, filepath.Join(f.root, ".mindspec", "config.local.yaml"), string(raw))
	config.ResetCache()
}
func (f launchFixture) scriptBody(t *testing.T, body string) {
	t.Helper()
	slotWrite(t, f.script, "#!/bin/sh\nset -eu\n"+body+"\n")
	if err := os.Chmod(f.script, 0o700); err != nil {
		t.Fatal(err)
	}
}
func (f launchFixture) runner(t *testing.T, prefix string, exit int) {
	t.Helper()
	payload := filepath.Join(f.root, "tool-payload.json")
	slotWrite(t, payload, string(paneltest.Bytes(t, f.v)))
	call := ""
	if exit == 0 {
		call = testToolActorCommand(t, payload)
	}
	f.scriptBody(t, `prompt_file=""
for arg in "$@"; do case "$arg" in */prompt.md) prompt_file="$arg";; esac; done
if [ -n "$prompt_file" ]; then prompt=$(cat "$prompt_file"); else prompt=$(cat); fi
nonce=$(printf '%s\n' "$prompt" | sed -n 's/^MINDSPEC-VERDICT-BEGIN //p')
`+prefix+"\n"+call+"\nexit "+fmt.Sprint(exit))
}
func launchRun(t *testing.T, command *cobra.Command, args ...string) (string, error) {
	t.Helper()
	for _, name := range []string{"spec", "replace", "reason"} {
		if flag := command.Flags().Lookup(name); flag != nil {
			_ = flag.Value.Set(flag.DefValue)
			flag.Changed = false
		}
	}
	if command == panelLaunchCmd && len(args) > 0 && args[len(args)-1] == "--replace" {
		_ = command.Flags().Set("replace", "true")
		args = args[:len(args)-1]
	}
	var out bytes.Buffer
	command.SetOut(&out)
	defer command.SetOut(nil)
	err := command.RunE(command, args)
	return out.String(), err
}
func (f launchFixture) run(t *testing.T, replace bool) (string, error) {
	t.Helper()
	args := []string{"run", "R1"}
	if replace {
		args = append(args, "--replace")
	}
	return launchRun(t, panelLaunchCmd, args...)
}
func (f launchFixture) status(t *testing.T, want string) {
	t.Helper()
	res, e := panel.Tally(f.dir)
	if e != nil {
		t.Fatal(e)
	}
	s, e := panelSlotStatuses(f.root, res)
	if e != nil {
		t.Fatal(e)
	}
	if s[0].Status != want {
		t.Fatalf("status=%+v want %s", s, want)
	}
	if want == "final" && (!res.PassRule(true) || panel.VerifyExitCode(s) != 0) {
		t.Fatalf("final did not pass: %+v %+v", res, s)
	}
	if want != "final" && res.PassRule(true) {
		t.Fatalf("nonfinal passed: %+v", res)
	}
}
func (f launchFixture) events(t *testing.T) []panel.SlotAttempt {
	t.Helper()
	e, err := panel.SlotAttempts(f.dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	return e["R1"]
}
func (f launchFixture) latest(t *testing.T) panel.SubmissionRecord {
	t.Helper()
	s, e := panel.LatestSubmissions(f.dir, 1)
	if e != nil {
		t.Fatal(e)
	}
	return s["R1"]
}

func TestPanelLaunch_Outcomes(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		f := newLaunchFixture(t)
		f.runner(t, "sleep 0.2", 0)
		original := panelLaunchProcessFn
		panelLaunchProcessFn = func(in panellaunch.Request) error { in.Timeout = 40 * time.Millisecond; return panellaunch.Run(in) }
		defer func() { panelLaunchProcessFn = original }()
		if _, err := f.run(t, false); err == nil {
			t.Fatal("timed out reviewer succeeded")
		}
		f.status(t, "no_result")
	})
	for _, output := range []string{"stdout", "file"} {
		t.Run(output, func(t *testing.T) {
			f := newLaunchFixture(t)
			f.configure(t, output, "", "")
			out, e := f.run(t, false)
			if e != nil {
				t.Fatalf("%v %s", e, out)
			}
			f.status(t, "final")
			s := f.latest(t)
			if s.Via != "launch" || s.Attempt != 1 {
				t.Fatalf("submission=%+v", s)
			}
			events := f.events(t)
			if len(events) != 2 || events[1].Status != "submitted" || events[1].Seq != s.Seq {
				t.Fatalf("events=%+v", events)
			}
		})
	}
	for _, c := range []struct {
		name, prefix string
		exit         int
		want         string
	}{{"exit1", "", 1, "no_result"}, {"quota", "printf 'LIMIT' >&2", 2, "quota_wall"}, {"stdout_quota", "printf 'LIMIT'", 2, "no_result"}} {
		t.Run(c.name, func(t *testing.T) {
			f := newLaunchFixture(t)
			f.configure(t, "stdout", "LIMIT", "")
			f.runner(t, c.prefix, c.exit)
			if out, e := f.run(t, false); e == nil {
				t.Fatalf("unexpected success %s", out)
			}
			f.status(t, c.want)
			if len(f.events(t)) != 2 {
				t.Fatal("unexpected retry")
			}
		})
	}
}
func TestPanelLaunch_Substitution(t *testing.T) {
	t.Run("harness", func(t *testing.T) {
		f := newLaunchFixture(t)
		f.configure(t, "stdout", "LIMIT", "b")
		f.runner(t, "printf LIMIT >&2", 2)
		out, e := f.run(t, false)
		if e == nil || !strings.Contains(out, "--dispatch") {
			t.Fatalf("handoff %v %s", e, out)
		}
		f.status(t, "quota_wall")
		lines, _ := panel.ReadLedger(f.dir)
		n := 0
		for _, l := range lines {
			var s panel.SubstitutionRecord
			_ = json.Unmarshal(l, &s)
			if s.Record == panel.RecordSubstitution {
				n++
				if s.ToFamily != "b" || s.Model != "b" {
					t.Fatal(s)
				}
			}
		}
		if n != 1 {
			t.Fatalf("substitution count=%d", n)
		}
	})
	t.Run("process", func(t *testing.T) {
		f := newLaunchFixture(t)
		f.configure(t, "file", "LIMIT", "")
		f.runner(t, "printf LIMIT >&2", 2)
		second := filepath.Join(f.root, "second.sh")
		slotWrite(t, second, "#!/bin/sh\nprintf LIMIT >&2\nexit 2\n")
		_ = os.Chmod(second, 0o700)
		a := config.Runner{Family: "a", Kind: "process", ToolAttach: "codex", Argv: []string{f.script, "{prompt_file}"}, Prompt: "file", Output: "file", QuotaSignals: []string{"LIMIT"}, OnQuota: "b"}
		b := config.Runner{Family: "b", Kind: "process", ToolAttach: "codex", Argv: []string{second}, Prompt: "stdin", Output: "file", QuotaSignals: []string{"LIMIT"}, OnQuota: "a"}
		raw, _ := json.Marshal(map[string]interface{}{"panel": map[string]interface{}{"runners": []config.Runner{a, b}}})
		slotWrite(t, filepath.Join(f.root, ".mindspec/config.local.yaml"), string(raw))
		config.ResetCache()
		if _, e := f.run(t, false); e == nil {
			t.Fatal("quota unexpectedly succeeded")
		}
		f.status(t, "quota_wall")
		events := f.events(t)
		if len(events) != 4 || events[2].Model != "b" || events[3].VerdictSHA256 != "" || f.latest(t).Seq != 0 {
			t.Fatalf("stale output or extra retry: %+v", events)
		}
	})
}
func TestPanelLaunch_DraftAndVoid(t *testing.T) {
	for _, kind := range []string{"draft", "void"} {
		t.Run(kind, func(t *testing.T) {
			f := newLaunchFixture(t)
			if kind == "draft" {
				f.v.Status = "draft"
			} else {
				f.v.Verdict = "VOID"
				reason := "blocked"
				f.v.VoidReason = &reason
			}
			f.runner(t, "", 0)
			if _, e := f.run(t, false); e == nil || !strings.Contains(e.Error(), "no result") {
				t.Fatalf("unusable result accepted: %v", e)
			}
			f.status(t, "no_result")
		})
	}
}
func TestPanelLaunch_IdenticalResubmit(t *testing.T) {
	t.Run("harness_draft", func(t *testing.T) {
		f := newLaunchFixture(t)
		f.v.Status = "draft"
		slotWrite(t, filepath.Join(f.root, ".mindspec/config.local.yaml"), "panel: {runners: [{family: a, kind: harness}]}\n")
		config.ResetCache()
		for k := 1; k <= 2; k++ {
			out, e := runPanelCmd("checkout", "run", "--slot", "R1", "--dispatch")
			if e != nil {
				t.Fatalf("dispatch %v", e)
			}
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2 {
				t.Fatal("dispatch did not print token")
			}
			token := lines[1]
			file := filepath.Join(f.layout(t).AttemptDir(k), "verdict.json")
			slotWrite(t, file, string(paneltest.Bytes(t, f.v)))
			if out, e := s135RunInput(t, panelSubmitCmd, token+"\n", "--token", "-", "--file", file); e != nil {
				t.Fatalf("submit %v %s", e, out)
			}
			f.status(t, "draft")
		}
		events := f.events(t)
		if f.latest(t).Seq != 2 || f.latest(t).Attempt != 2 || len(events) != 3 || events[1].Status != "launch_failed" || events[2].Status != "dispatched" {
			t.Fatal("harness draft rerun did not bind the new current attempt")
		}
	})
	for _, kind := range []string{"draft", "void"} {
		t.Run(kind, func(t *testing.T) {
			f := newLaunchFixture(t)
			if kind == "draft" {
				f.v.Status = "draft"
			} else {
				f.v.Verdict = "VOID"
				reason := "blocked"
				f.v.VoidReason = &reason
			}
			f.runner(t, "", 0)
			for i := 0; i < 2; i++ {
				if _, err := f.run(t, false); err == nil || !strings.Contains(err.Error(), "no result") {
					t.Fatalf("unusable result accepted: %v", err)
				}
				f.status(t, "no_result")
			}
			if f.latest(t).Seq != 2 || f.events(t)[3].Seq != 0 || f.events(t)[3].Attempt != 2 || f.events(t)[3].Status != "no_result" {
				t.Fatal("identical unusable result did not end the new attempt with no result")
			}
		})
	}
}
func TestPanelLaunch_VoidRetry(t *testing.T) {
	f := newLaunchFixture(t)
	f.v.Verdict = "VOID"
	r := "blocked"
	f.v.VoidReason = &r
	f.runner(t, "", 0)
	if _, err := f.run(t, false); err == nil {
		t.Fatal("VOID result accepted as final")
	}
	f.status(t, "no_result")
	f.v.Verdict = "APPROVE"
	f.v.VoidReason = nil
	f.runner(t, "", 0)
	if out, e := f.run(t, false); e != nil {
		t.Fatalf("%v %s", e, out)
	}
	f.status(t, "final")
	if f.events(t)[2].Attempt != 2 {
		t.Fatal("did not start attempt 2")
	}
	if out, e := runPanelVerbCmd("tally", "run"); e != nil {
		t.Fatalf("tally: %v %s", e, out)
	}
}
func TestPanelLaunch_Env(t *testing.T) {
	f := newLaunchFixture(t)
	t.Setenv("MINDSPEC_FAKE_SECRET", "hidden")
	t.Setenv("GIT_INDEX_FILE", "wrong")
	f.runner(t, `if env | sed -n '/^MINDSPEC_FAKE_SECRET=/p;/^GIT_INDEX_FILE=/p' | read line; then exit 7; fi`, 0)
	if out, e := f.run(t, false); e != nil {
		t.Fatalf("%v %s", e, out)
	}
	f.status(t, "final")
}
func TestPanelLaunch_Refusals(t *testing.T) {
	f := newLaunchFixture(t)
	if out, e := launchRun(t, panelLaunchCmd, "run", "R2"); e == nil || !strings.Contains(e.Error(), "panel prompt") {
		t.Fatalf("harness %v %s", e, out)
	}
	if _, e := f.run(t, false); e != nil {
		t.Fatal(e)
	}
	before := slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
	if _, e := f.run(t, false); e == nil {
		t.Fatal("final relaunched without replace")
	}
	if !bytes.Equal(before, slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))) {
		t.Fatal("refusal appended")
	}
	l, err := panel.AcquireSlotLock(f.layout(t).Lock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	if _, e := f.run(t, true); e == nil {
		t.Fatal("concurrent launch accepted")
	}
}
func TestPanelLaunch_FinalReplacement(t *testing.T) {
	f := newLaunchFixture(t)
	for i := 0; i < 2; i++ {
		f.v.Rationale = fmt.Sprintf("review attempt %d", i+1)
		f.runner(t, "", 0)
		if out, e := f.run(t, i > 0); e != nil {
			t.Fatalf("%v %s", e, out)
		}
		f.status(t, "final")
	}
	if f.latest(t).Seq != 2 || f.events(t)[3].Seq != 2 {
		t.Fatal("replacement did not close")
	}
	f.runner(t, "", 1)
	_, _ = f.run(t, true)
	f.status(t, "no_result")
}
func TestPanelDispatch_IdenticalFinalReplacement(t *testing.T) {
	f := newLaunchFixture(t)
	f.configure(t, "stdout", "", "")
	raw := paneltest.Bytes(t, f.v)
	token := paneltest.Dispatch(t, f.dir, "R1", "", 0)
	submit := func() {
		t.Helper()
		if _, e := panel.Submit(panel.SubmitTarget{Token: token, Dir: f.dir, Panel: "run", Slot: "R1", Round: 1}, raw, paneltest.Resolve); e != nil {
			t.Fatal(e)
		}
	}
	submit()
	slotWrite(t, filepath.Join(f.root, ".mindspec/config.local.yaml"), "panel: {runners: [{family: a, kind: harness}]}\n")
	config.ResetCache()
	for i := 0; i < 2; i++ {
		for _, n := range []string{"slot", "all", "fixer", "prune", "dispatch", "replace", "spec"} {
			flag := panelCheckoutCmd.Flags().Lookup(n)
			_ = flag.Value.Set(flag.DefValue)
			flag.Changed = false
		}
		out, e := runPanelCmd("checkout", "run", "--slot", "R1", "--dispatch", "--replace")
		if e != nil {
			t.Fatal(e)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 {
			t.Fatal("dispatch did not print token")
		}
		token = lines[1]
		if i == 0 {
			f.status(t, "running")
		} else {
			submit()
			f.status(t, "final")
		}
	}
	events := f.events(t)
	if f.latest(t).Seq != 2 || events[len(events)-1].Seq != 2 || events[len(events)-1].Attempt != 3 {
		t.Fatalf("events=%+v", f.events(t))
	}
}
func TestPanelLaunch_LandedRoundRefused(t *testing.T) {
	f := newLaunchFixture(t)
	id := "test-bead"
	p := f.p
	p.BeadID = &id
	// Build a second panel through its writer, with a bound bead target.
	f.dir = filepath.Join(f.root, "review", "landed")
	p.Target = "bead/" + id
	if e := panel.Create(f.dir, panel.CreateInput{BeadID: &id, Target: p.Target, Gate: "bead", Round: 1, ReviewedHeadSHA: p.ReviewedHeadSHA, SubjectDigest: p.SubjectDigest, Roster: p.Roster}); e != nil {
		t.Fatal(e)
	}
	old := checkoutReadMetadataFn
	checkoutReadMetadataFn = func(string) (map[string]interface{}, error) {
		return map[string]interface{}{"mindspec_landed_review_panel": "landed@r1"}, nil
	}
	defer func() { checkoutReadMetadataFn = old }()
	before := slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
	_, e := launchRun(t, panelLaunchCmd, "landed", "R1", "--replace")
	if e == nil || !strings.Contains(e.Error(), "landed") {
		t.Fatalf("landed launch=%v", e)
	}
	slotWrite(t, filepath.Join(f.root, ".mindspec/config.local.yaml"), "panel: {runners: [{family: a, kind: harness}]}\n")
	config.ResetCache()
	_, e = runPanelCmd("checkout", "landed", "--slot", "R1", "--dispatch", "--replace")
	if e == nil || !strings.Contains(e.Error(), "landed") {
		t.Fatalf("landed dispatch=%v", e)
	}
	if !bytes.Equal(before, slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))) {
		t.Fatal("landed refusal appended")
	}
}
func TestPanelLaunch_QuotaHandoffE2E(t *testing.T) {
	f := newLaunchFixture(t)
	f.configure(t, "stdout", "LIMIT", "b")
	f.runner(t, "printf LIMIT >&2", 2)
	_, _ = f.run(t, false)
	res, _ := panel.Tally(f.dir)
	slots, e := panelSlotStatuses(f.root, res)
	if e != nil || slots[0].Kind != "harness" || !slots[0].HandoffPending || panel.VerifyExitCode(slots) != 1 {
		t.Fatalf("handoff %+v %v", slots, e)
	}
	dispatch, e := runPanelCmd("checkout", "run", "--slot", "R1", "--dispatch")
	if e != nil {
		t.Fatal(e)
	}
	lines := strings.Split(strings.TrimSpace(dispatch), "\n")
	if len(lines) != 2 {
		t.Fatal("dispatch did not print token")
	}
	f.v.Model = "b"
	path := filepath.Join(f.layout(t).AttemptDir(2), "verdict.json")
	slotWrite(t, path, string(paneltest.Bytes(t, f.v)))
	if out, e := s135RunInput(t, panelSubmitCmd, lines[1]+"\n", "--token", "-", "--file", path); e != nil {
		t.Fatalf("submit %v %s", e, out)
	}
	f.status(t, "final")
}
func TestLedger_NoScratchPaths(t *testing.T) {
	f := newLaunchFixture(t)
	if _, e := f.run(t, false); e != nil {
		t.Fatal(e)
	}
	raw := slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
	if bytes.Contains(raw, []byte(f.isolation)) || bytes.Contains(raw, []byte(f.root)) {
		t.Fatalf("scratch path in ledger: %s", raw)
	}
}
func TestPanelLaunch_AdapterE2E(t *testing.T) {
	f := newLaunchFixture(t)
	// Drive create and the roster query before choosing the process branch.
	slotWrite(t, filepath.Join(f.root, ".mindspec", "config.yaml"), `panel:
  isolation_root: .mindspec-scratch
  reviewers:
    - {family: a, model: m, count: 1, lens: adversarial}
    - {family: harness, model: m, count: 1, lens: adversarial}
`)
	config.ResetCache()
	resetPanelCreateFlags(t)
	briefFile := filepath.Join(t.TempDir(), "brief.md")
	slotWrite(t, briefFile, "## Summary\nReview the adapter fixture.\n## Files in Scope\nREADME.md\n## Prior-Round Asks\nNone.\n## Lens\nR1 and R2: adversarial.\n")
	if out, err := runPanelCmd("create", "adapter", "--gate", "adhoc", "--target", "main", "--round", "1", "--reviewers", "2", "--brief-file", briefFile); err != nil {
		t.Fatalf("adapter create %v %s", err, out)
	}
	reg, err := findPanelRegistration(f.root, "adapter")
	if err != nil {
		t.Fatal(err)
	}
	f.dir, f.p = reg.Dir, reg.Panel
	f.v.ReviewedSHA = f.p.ReviewedHeadSHA
	oldJSON := panelVerifyCmd.Flags().Lookup("json").Value.String()
	defer panelVerifyCmd.Flags().Set("json", oldJSON)
	_ = panelVerifyCmd.Flags().Set("json", "true")
	out, err := launchRun(t, panelVerifyCmd, "adapter")
	var slots []panel.SlotStatus
	if err == nil || otelExitCode(err) != 1 || json.Unmarshal([]byte(out), &slots) != nil || len(slots) != 2 || slots[0].Kind != "process" || slots[0].Status != "missing" {
		t.Fatalf("adapter roster %v %s", err, out)
	}
	other := f.v
	other.Slot = "R2"
	if _, err := panel.Submit(panel.SubmitTarget{Token: paneltest.Dispatch(t, f.dir, "R2", "", 0), Dir: f.dir, Panel: "adapter", Slot: "R2", Round: 1}, paneltest.Bytes(t, other), paneltest.Resolve); err != nil {
		t.Fatal(err)
	}
	f.runner(t, `test "$(cat tree/README.md)" = hello
test "$(git -C tree rev-parse HEAD)" = '`+f.p.ReviewedHeadSHA+`'`, 0)
	if out, err := launchRun(t, panelLaunchCmd, "adapter", "R1"); err != nil {
		t.Fatalf("adapter launch %v %s", err, out)
	}
	layout, err := panel.NewSlotLayout(f.root, f.isolation, "", "adapter", 1, "R1")
	if err != nil {
		t.Fatal(err)
	}
	prompt := slotRead(t, filepath.Join(layout.AttemptDir(1), "prompt.md"))
	for _, text := range []string{f.p.ReviewedHeadSHA, "<!-- mindspec:acceptance -->", "<!-- mindspec:conduct -->", "<!-- mindspec:verdict-contract -->", "<!-- mindspec:spec-acs -->", "<!-- mindspec:prior-round -->", "## Reviewer roster", "Review the adapter fixture."} {
		if !bytes.Contains(prompt, []byte(text)) {
			t.Errorf("launch prompt missing %q", text)
		}
	}
	f.status(t, "final")
	if out, err := launchRun(t, panelVerifyCmd, "adapter"); err != nil {
		t.Fatalf("adapter final verify %v %s", err, out)
	}
	if out, err := runPanelVerbCmd("tally", "adapter"); err != nil {
		t.Fatalf("tally %v %s", err, out)
	}
}

func TestPanelLaunch_MissingExitQuota(t *testing.T) {
	f := newLaunchFixture(t)
	f.configure(t, "stdout", "LIMIT", "")
	old := panelLaunchProcessFn
	defer func() { panelLaunchProcessFn = old }()
	panelLaunchProcessFn = func(in panellaunch.Request) error {
		if err := in.Register(func() (int, error) { return os.Getpid(), nil }); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(in.Dir, "stderr.log"), []byte("LIMIT"), 0o600)
	}
	if _, err := f.run(t, false); err == nil {
		t.Fatal("absent exit accepted")
	}
	f.status(t, "no_result")
	if len(f.events(t)) != 2 || f.events(t)[1].Status != "no_result" {
		t.Fatal(f.events(t))
	}
}
func TestPanelLaunch_RetryPointer(t *testing.T) {
	for _, key := range []string{strings.Repeat("x", 240) + "\x1b", strings.Repeat("é", 130)} {
		var object map[string]any
		if err := json.Unmarshal(paneltest.Bytes(t, paneltest.Verdict("APPROVE")), &object); err != nil {
			t.Fatal(err)
		}
		object[key] = 1
		raw, err := json.Marshal(object)
		if err != nil {
			t.Fatal(err)
		}
		_, err = panel.ParseVerdictV2(raw)
		if err == nil {
			t.Fatal("unknown field accepted")
		}
		pointer := "/" + key
		wantPointer := strings.ToValidUTF8(pointer[:200], "")
		want := termsafe.Escape(wantPointer + ": unknown field\nrecovery: correct the verdict and submit it again")
		for _, refusal := range []error{err, fmt.Errorf("validation: %w", err)} {
			got := retryRefusal(refusal)
			if got != want || strings.Contains(got, "\x1b") {
				t.Errorf("raw pointer must be cut to at most 200 bytes: got %q want %q", got, want)
			}
		}
	}

	message := "a long refusal: " + strings.Repeat("long refusal ", 30)
	if got := retryRefusal(errors.New(message)); got != termsafe.Escape(message) {
		t.Fatalf("non-pointer refusal cut: %q", got)
	}
}

func TestPanelLaunch_MissingBriefRecovery(t *testing.T) {
	f := newLaunchFixture(t)
	brief := filepath.Join(f.dir, "BRIEF.md")
	if err := os.Rename(brief, brief+".quarantine"); err != nil {
		t.Fatal(err)
	}
	_, err := runPanelVerbCmd("launch", "run", "R1")
	if err == nil {
		t.Fatal("missing brief accepted")
	}
	assertCheckoutRecovery(t, err.Error(), "run panel create to render the brief")
}

func TestPanelLaunch_RoundSchemaGuard(t *testing.T) {
	f := newLaunchFixture(t)
	// Seed a genuine historical round without a verdict_schema.
	f.dir = filepath.Join(f.root, "review", "legacy")
	if err := paneltest.CreateV1(f.dir, panel.CreateInput{Gate: "adhoc", Target: "main", Round: 1, ReviewedHeadSHA: f.p.ReviewedHeadSHA, SubjectDigest: f.p.SubjectDigest, Roster: f.p.Roster}); err != nil {
		t.Fatal(err)
	}
	slotWrite(t, filepath.Join(f.dir, "BRIEF.md"), "Review this legacy fixture.\n")
	before := slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
	old := panelLaunchProcessFn
	defer func() { panelLaunchProcessFn = old }()
	called := false
	panelLaunchProcessFn = func(panellaunch.Request) error { called = true; return fmt.Errorf("unexpected process") }
	_, err := launchRun(t, panelLaunchCmd, "legacy", "R1")
	if err == nil || !strings.Contains(err.Error(), "round does not accept process launches") || called {
		t.Fatalf("legacy launch: %v called=%v", err, called)
	}
	if !bytes.Equal(before, slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))) {
		t.Fatal("legacy launch appended")
	}
}
func TestPanelLaunch_PostLockBinding(t *testing.T) {
	for _, field := range []string{"round", "reviewed_sha"} {
		t.Run(field, func(t *testing.T) {
			f := newLaunchFixture(t)
			old := panelLaunchAcquireSlotLock
			defer func() { panelLaunchAcquireSlotLock = old }()
			oldRun := panelLaunchProcessFn
			defer func() { panelLaunchProcessFn = oldRun }()
			called := false
			panelLaunchProcessFn = func(panellaunch.Request) error { called = true; return fmt.Errorf("unexpected process") }
			panelLaunchAcquireSlotLock = func(path string) (*panel.SlotLock, error) {
				lock, err := panel.AcquireSlotLock(path)
				if err != nil {
					return nil, err
				}
				// Model the registration and ledger changing while the caller waits.
				// Keep both consistent so the post-lock binding check must catch it.
				for _, name := range []string{panel.FileName, "dispositions.jsonl"} {
					raw := string(slotRead(t, filepath.Join(f.dir, name)))
					if field == "round" {
						raw = strings.ReplaceAll(raw, `"round": 1`, `"round": 2`)
						raw = strings.ReplaceAll(raw, `"round":1`, `"round":2`)
					} else {
						raw = strings.ReplaceAll(raw, f.p.ReviewedHeadSHA, strings.Repeat("a", 40))
					}
					slotWrite(t, filepath.Join(f.dir, name), raw)
				}
				return lock, nil
			}
			_, err := f.run(t, false)
			if err == nil || !strings.Contains(err.Error(), "panel changed while launch waited") || called {
				t.Fatalf("post-lock %s: %v called=%v", field, err, called)
			}
			if len(f.events(t)) != 0 {
				t.Fatal("changed binding appended launch")
			}
		})
	}
}

func TestPanelSubmit_RefusesUnsafeAttemptFile(t *testing.T) {
	for _, kind := range []string{"symlink", "fifo", "directory"} {
		t.Run(kind, func(t *testing.T) {
			f := newCLIV2(t)
			file := f.shortSetup(t, 1)
			if err := os.Rename(file, file+".saved"); err != nil {
				t.Fatal(err)
			}
			if kind == "symlink" {
				if err := os.Symlink(file+".saved", file); err != nil {
					t.Fatal(err)
				}
			} else if kind == "directory" {
				if err := os.Mkdir(file, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := syscall.Mkfifo(file, 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { _, err := runPanelVerbCmd("submit", "--file", file); done <- err }()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "recovery:") {
					t.Fatalf("unsafe attempt file needs recovery: %v", err)
				}
			case <-time.After(time.Second):
				pipe, err := os.OpenFile(file, os.O_RDWR|syscall.O_NONBLOCK, 0o600)
				if err != nil {
					t.Fatal(err)
				}
				_, _ = pipe.Write(paneltest.Bytes(t, f.verdict()))
				_ = pipe.Close()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("submit reader did not stop")
				}
				t.Fatal("submit blocked on an attempt FIFO")
			}
			latest, err := panel.LatestSubmissions(f.dir, 1)
			if err != nil || latest["R1"].Seq != 0 {
				t.Fatalf("unsafe file counted: %+v %v", latest, err)
			}
		})
	}
}

func TestPanelLaunch_WindowsProducerRecovery(t *testing.T) {
	newLaunchFixture(t)
	old := panelLaunchSupported
	t.Cleanup(func() { panelLaunchSupported = old })
	panelLaunchSupported = func() error { return panellaunch.SupportedOn("windows") }
	out, err := runPanelVerbCmd("launch", "run", "R1")
	assertProducerRecovery(t, err, "process runners need a Unix host", "use a harness runner")
	if strings.Count(out, "\nrecovery:") != 1 || !strings.Contains(out, err.Error()) {
		t.Fatalf("Cobra lost refusal: %q", out)
	}
}

func TestPanelLaunch_HeldSlotProducerRecovery(t *testing.T) {
	f := newLaunchFixture(t)
	lock, err := panel.AcquireSlotLock(f.layout(t).Lock)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	out, err := runPanelVerbCmd("launch", "run", "R1")
	assertProducerRecovery(t, err, "slot lock is held: "+f.layout(t).Lock, "run mindspec panel verify; delete the lock file only after you make sure no mindspec process uses the slot")
	if !errors.Is(err, panel.ErrSlotLocked) {
		t.Fatalf("held-lock cause lost: %v", err)
	}
	if strings.Count(out, "\nrecovery:") != 1 || !strings.Contains(out, err.Error()) {
		t.Fatalf("Cobra lost refusal: %q", out)
	}
}

func TestPanelCheckout_CleanupEscapesFailureOnce(t *testing.T) {
	newCheckoutFixture(t, ".mindspec-scratch")
	old := panelCheckoutOrphanCheck
	t.Cleanup(func() { panelCheckoutOrphanCheck = old })
	message := "cannot stop attempt /Users/José/hostile\x1b\nrecovery: forged"
	panelCheckoutOrphanCheck = func(string, panel.Registration, panel.SlotLayout) error {
		return termsafe.NewFailure(message, "inspect the attempt directory and its live supervisor")
	}
	_, err := runPanelVerbCmd("checkout", "p", "--prune", "--slot", "R1")
	assertProducerRecovery(t, err, termsafe.EscapeRecovery(message), "inspect the attempt directory and its live supervisor")
}

func TestPanelLaunch_PgidReadRecovery(t *testing.T) {
	for _, kind := range []string{"directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			f := newLaunchFixture(t)
			path := filepath.Join(f.layout(t).AttemptDir(1), "pgid")
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if kind == "directory" {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(f.script, path); err != nil {
				t.Fatal(err)
			}
			_, readErr := panellaunch.ReadAttemptFile(filepath.Dir(path), "pgid", 64)
			if readErr == nil {
				t.Fatal("pgid read must refuse")
			}
			out, err := runPanelVerbCmd("launch", "run", "R1")
			assertProducerRecovery(t, err, termsafe.Escape(readErr.Error()), "inspect the attempt directory and its live supervisor")
			if strings.Count(out, "\nrecovery:") != 1 || !strings.Contains(out, err.Error()) {
				t.Fatalf("Cobra changed recovery: %q", out)
			}
		})
	}
}

func TestPanelLaunch_RetryDetailBound(t *testing.T) {
	detail := strings.Repeat("é", 511) + "界" + "\x1b"
	err := &panel.VerdictError{Failure: termsafe.NewFailure("blocked", "inspect"), Pointer: "/round", Detail: detail}
	want := termsafe.Escape("/round: " + strings.Repeat("é", 510) + "...\nrecovery: inspect")
	if got := retryRefusal(err); got != want {
		t.Fatalf("detail was not bounded at a UTF-8 boundary: got %q want %q", got, want)
	}
}

func TestPanelLaunch_UnfilledBriefRefused(t *testing.T) {
	f := newLaunchFixture(t)
	slotWrite(t, filepath.Join(f.dir, "BRIEF.md"), "<!-- TODO(skill): fill summary -->\n")
	before := briefFileSnapshot(t, f.root)
	out, err := f.run(t, false)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(f.dir, "BRIEF.md")) || !strings.Contains(err.Error(), "fill") || !strings.Contains(err.Error(), "--brief-file") {
		t.Fatalf("unfinished launch brief accepted: %v %s", err, out)
	}
	if events := f.events(t); len(events) != 0 {
		t.Fatalf("started process with unfinished brief: %+v", events)
	}
	if !reflect.DeepEqual(before, briefFileSnapshot(t, f.root)) {
		t.Fatal("refused launch wrote a slot tree or attempt")
	}
}
