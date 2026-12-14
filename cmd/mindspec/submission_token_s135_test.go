package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/panellaunch"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/spf13/cobra"
)

func s135RunInput(t *testing.T, cmd *cobra.Command, input string, args ...string) (string, error) {
	t.Helper()
	cmd.SetIn(strings.NewReader(input))
	defer cmd.SetIn(nil)
	return kernelPanelRun(t, cmd, args...)
}

func s135NoArgToken(t *testing.T, f *kerneltest.Fixture, token string, cmd *cobra.Command) {
	t.Helper()
	for _, arg := range cmd.Flags().Args() {
		if strings.Contains(arg, token) {
			t.Fatal("credential in Cobra args")
		}
	}
	for _, args := range f.Fake.Calls {
		for _, arg := range args {
			if strings.Contains(arg, token) {
				t.Fatal("credential in tracker args")
			}
		}
	}
}

func TestS135TokenNotStored(t *testing.T) {
	t.Run("dispatch", func(t *testing.T) {
		f := newLaunchFixture(t)
		out, err := runPanelVerbCmd("checkout", "run", "--slot", "R2", "--dispatch", "--replace")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 || len(lines[1]) != 64 {
			t.Fatal("dispatch must print directory then token")
		}
		events, err := panel.SlotAttempts(f.dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		var hash string
		for _, event := range events["R2"] {
			if event.Status == "dispatched" {
				hash = event.TokenSHA256
			}
		}
		if !panel.TokenMatches(lines[1], hash) {
			t.Fatal("dispatch did not store hash")
		}
		common := slotTestGit(t, f.root, "rev-parse", "--git-common-dir")
		if !filepath.IsAbs(common) {
			common = filepath.Join(f.root, common)
		}
		paneltest.AssertTokenAbsent(t, lines[1], f.root, common, lines[0], f.dir)
	})
	t.Run("lease", func(t *testing.T) {
		f, args := s135SubmitCase(t, "lens")
		s135Runner(t, f)
		out, err := kernelPanelRun(t, leaseCmd, args[0], "--take", "--reason", "replace actor")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Fields(out)
		if len(lines) != 4 || len(lines[3]) != 64 {
			t.Fatal("lease must print independent tokens")
		}
		lease, _, err := kernel.Decode[kernel.LeaseRecord](f.State().Records[args[0]].Metadata, kernel.KeyLease)
		f.Must(err)
		if !panel.TokenMatches(lines[3], lease.SubmissionSHA256) {
			t.Fatal("lease did not store hash")
		}
		common := actorCmdGit(t, f, "rev-parse", "--git-common-dir")
		if !filepath.IsAbs(common) {
			common = filepath.Join(f.Root, common)
		}
		paneltest.AssertTokenAbsent(t, lines[3], f.Root, common)
		s135NoArgToken(t, f, lines[3], leaseCmd)
	})
}

func TestS135TokenFileStdin(t *testing.T) {
	for _, kind := range []string{"implement", "lens", "review-slot"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			token := args[2]
			args[2] = "-"
			_, err := s135RunInput(t, submitCmd, token+"\n", args...)
			f.Must(err)
			row := f.State().Records[args[0]]
			if row.Status != "closed" || row.Metadata[kernel.KeyClose] == nil {
				t.Fatal("stdin token did not receipt step")
			}
			s135NoArgToken(t, f, token, submitCmd)
		})
	}
}

func TestS135LeaseFileStdin(t *testing.T) {
	for _, operation := range []string{"submit", "renew", "release"} {
		for _, mode := range []string{"stdin", "file"} {
			t.Run(operation+"/"+mode, func(t *testing.T) {
				f, args := s135SubmitCase(t, "lens")
				s135Runner(t, f)
				lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: args[0], Take: true, Reason: "new actor"}, kernel.LeaseDeps{})
				f.Must(err)
				cmd := leaseCmd
				argv := []string{args[0], "--" + operation}
				if operation == "submit" {
					id := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix", "halt")
					cmd = submitCmd
					argv = []string{id, "--answer", "fix"}
				}
				input := ""
				if mode == "stdin" {
					argv = append(argv, "--lease", "-")
					input = lease.Token + "\n"
				} else {
					file := filepath.Join(t.TempDir(), "lease")
					f.Must(os.WriteFile(file, []byte(lease.Token+"\n"), 0600))
					argv = append(argv, "--lease-file", file)
				}
				_, err = s135RunInput(t, cmd, input, argv...)
				f.Must(err)
				if operation == "submit" {
					row := f.State().Records[argv[0]]
					answer, _, err := kernel.Decode[kernel.DecisionAnswer](row.Metadata, kernel.KeyAnswer)
					f.Must(err)
					if row.Status != "closed" || answer.Option != "fix" {
						t.Fatal("decision answer was not recorded")
					}
				}
				s135NoArgToken(t, f, lease.Token, cmd)
			})
		}
	}
}

func s135TwoSlotFixture(t *testing.T) (*kerneltest.Fixture, string, string, string) {
	t.Helper()
	kerneltest.SetClock(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	f, gate, head := kernelPanelFixtureIDs(t, false)
	rebindWrite(t, f.Root, ".gitignore", ".mindspec/phase.lock\n.mindspec-scratch/\n")
	f.Must(os.MkdirAll(filepath.Join(f.Root, ".mindspec-scratch"), 0700))
	rebindWrite(t, f.Root, ".mindspec/config.yaml", "panel:\n  reviewers:\n    - family: harness\n      model: test-model\n      lens: correctness\n      count: 1\n    - family: codex\n      model: test-model\n      lens: correctness\n      count: 1\n  runners:\n    - family: harness\n      kind: harness\n    - family: codex\n      kind: process\n      argv: [codex, exec]\n      prompt: stdin\n      tool_attach: codex\n")
	config.ResetCache()
	kernelPanelAuthorise(f, gate, head, 1, 2)
	kerneltest.Register(f, gate, kernel.RegistrationRecord{Slug: "review", Round: 1, Subject: head, Slots: []string{"R1", "R2"}})
	dir := filepath.Join(f.SpecDir, "reviews", "review")
	rebindWrite(t, dir, "BRIEF.md", "Review this local fixture.\n")
	_, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	s135Runner(t, f)
	old := checkoutReadMetadataFn
	checkoutReadMetadataFn = func(string) (map[string]interface{}, error) { return map[string]interface{}{}, nil }
	t.Cleanup(func() { checkoutReadMetadataFn = old; config.ResetCache() })
	return f, gate, head, dir
}

func TestS135KernelGateTwoSlots(t *testing.T) {
	f, gate, head, dir := s135TwoSlotFixture(t)
	for _, slot := range []string{"R1", "R2"} {
		id := gate + ".r1." + slot
		if _, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := kernelPanelRun(t, panelCheckoutCmd, "review", "--spec", f.SpecID, "--slot", "R1", "--dispatch")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatal("dispatch output lacks token")
	}
	v := paneltest.Verdict("APPROVE")
	v.Model = "test-model"
	v.ReviewedSHA = head
	file := filepath.Join(lines[0], "attempt-1", "payload.json")
	f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0600))
	_, err = s135RunInput(t, panelSubmitCmd, lines[1]+"\n", "review", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--token", "-", "--file", file)
	f.Must(err)
	old := panelLaunchProcessFn
	panelLaunchProcessFn = func(req panellaunch.Request) error {
		root, target := attachTarget(t, req.Argv)
		if err := req.Register(func() (int, error) { return 999999, nil }); err != nil {
			return err
		}
		v.Slot = "R2"
		return localToolCall(root, target, req.ToolToken, paneltest.Bytes(t, v))
	}
	t.Cleanup(func() { panelLaunchProcessFn = old })
	_, err = kernelPanelRun(t, panelLaunchCmd, "review", "R2", "--spec", f.SpecID)
	f.Must(err)
	for _, slot := range []string{"R1", "R2"} {
		row := f.State().Records[gate+".r1."+slot]
		receipt, has, err := kernel.Decode[kernel.Receipt](row.Metadata, kernel.KeyClose)
		f.Must(err)
		if row.Status != "closed" || !has || receipt.RecordSHA256 == "" {
			t.Fatal("slot not receipted")
		}
	}
	result, err := kernel.TallyPanel(f.State(), panel.Registration{Dir: dir})
	f.Must(err)
	if !result.PassRule(true) {
		t.Fatal("two-slot round did not tally")
	}
}

func TestS135TokenDashFileDash(t *testing.T) {
	f := newLaunchFixture(t)
	out, err := runPanelVerbCmd("checkout", "run", "--slot", "R2", "--dispatch", "--replace")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 {
		t.Fatal("missing dispatch token")
	}
	v := paneltest.Verdict("APPROVE")
	v.Slot, v.ReviewedSHA = "R2", f.p.ReviewedHeadSHA
	before := s135PanelSnapshot(t, f.dir)
	_, err = s135RunInput(t, panelSubmitCmd, lines[1]+"\n"+string(paneltest.Bytes(t, v)), "run", "--slot", "R2", "--round", "1", "--token", "-", "--file", "-")
	if err == nil || !strings.Contains(err.Error(), "cannot share stdin") {
		t.Fatal("shared stdin was accepted")
	}
	if before != s135PanelSnapshot(t, f.dir) {
		t.Fatal("shared stdin changed state")
	}
}

func TestS135CmdLaunchNoLease(t *testing.T) {
	original := panelLaunchProcessFn
	panelLaunchProcessFn = func(req panellaunch.Request) error { return req.Register(func() (int, error) { return 999999, nil }) }
	defer func() { panelLaunchProcessFn = original }()

	for _, slot := range []string{"R1", "R2"} {
		t.Run(slot, func(t *testing.T) {
			f, gate, _, dir := s135TwoSlotFixture(t)
			before := kerneltest.Snapshot(t, f)
			var out string
			var err error
			if slot == "R1" {
				out, err = kernelPanelRun(t, panelCheckoutCmd, "review", "--spec", f.SpecID, "--slot", slot, "--dispatch")
			} else {
				out, err = kernelPanelRun(t, panelLaunchCmd, "review", slot, "--spec", f.SpecID)
			}
			if err == nil || !strings.Contains(err.Error(), "mindspec lease '"+gate+".r1."+slot+"'") {
				t.Fatalf("wrong no-lease refusal: %v", err)
			}
			if strings.TrimSpace(out) != "" {
				t.Fatal("failed launch printed a token")
			}
			if before != kerneltest.Snapshot(t, f) {
				t.Fatal("failed launch changed store")
			}
			events, err := panel.SlotAttempts(dir, 1)
			f.Must(err)
			if len(events[slot]) != 0 {
				t.Fatal("failed launch stored a hash")
			}
		})
	}
}

func TestS135CmdToolBinding(t *testing.T) {
	f, args := s135SubmitCase(t, "implement")
	rebindWrite(t, f.Root, ".mindspec/config.yaml", "panel:\n  runners:\n    - family: codex\n      kind: process\n      argv: [codex, exec]\n      prompt: stdin\n      tool_attach: codex\n")
	config.ResetCache()
	s135Runner(t, f)
	// A taken implementation lease already has a worktree and claim base.
	out, err := kernelPanelRun(t, leaseCmd, args[0], "--take", "--reason", "bound actor", "--tool-binding", "codex")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 5 {
		t.Fatal("missing attach output")
	}
	token := lines[2]
	attach := strings.Join(lines[3:], "\n")
	if strings.Contains(attach, token) || strings.Count(attach, "\n-c\n") != 6 {
		t.Fatal("attach entries leak token or lack six settings")
	}
	var entry struct {
		Command string
		Args    []string
		EnvVars []string `json:"env_vars"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &entry); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lines[3], args[0]) || !strings.Contains(lines[3], panel.ToolTokenVariable) {
		t.Fatal("attach entry not bound")
	}
	for _, setting := range []string{"mcp_servers.mindspec.command=", "mcp_servers.mindspec.args=", "mcp_servers.mindspec.env_vars=[\"MINDSPEC_TOOL_TOKEN\"]", "mcp_servers.mindspec.default_tools_approval_mode=\"approve\"", "sandbox_workspace_write.exclude_slash_tmp=true", "sandbox_workspace_write.exclude_tmpdir_env_var=true"} {
		if !strings.Contains(attach, setting) {
			t.Fatal("missing required attach setting")
		}
	}
	var target panel.ToolTarget
	if len(entry.Args) != 5 || json.Unmarshal([]byte(entry.Args[4]), &target) != nil {
		t.Fatal("bad attach target")
	}
	raw, _ := json.Marshal(map[string]string{"step": args[0], "commit": args[len(args)-1]})
	if err := localToolCall(f.Root, target, "", raw); err == nil || !strings.Contains(err.Error(), panel.ToolTokenVariable) {
		t.Fatal("bound server accepted missing variable")
	}
	withTestChdir(t, t.TempDir())
	if err := localToolCall(f.Root, target, token, raw); err != nil {
		t.Fatal(err)
	}
	if f.State().Records[args[0]].Status != "closed" {
		t.Fatal("bound tool did not close step")
	}
}

func s135AssertCmdRefusal(t *testing.T, f *kerneltest.Fixture, input string, cmd *cobra.Command, args []string, want string) error {
	t.Helper()
	before := kerneltest.Snapshot(t, f)
	_, err := s135RunInput(t, cmd, input, args...)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("wanted %q refusal, got %v", want, err)
	}
	if kerneltest.Snapshot(t, f) != before {
		t.Fatal("refusal changed the store or git")
	}
	return err
}

func TestS135CmdAgentLeaseRefused(t *testing.T) {
	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge", "review-slot"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: args[0], Take: true, Reason: "lease input"}, kernel.LeaseDeps{EnsureWorktree: func(_, _, _ string) (string, error) { return f.Root, nil }})
			f.Must(err)
			if kind == "review-slot" {
				paneltest.Dispatch(t, filepath.Dir(args[len(args)-1]), "R1", args[0], lease.Lease.Generation)
			}
			argv := append([]string{}, args...)
			argv[1], argv[2] = "--lease", lease.Token
			refusal := s135AssertCmdRefusal(t, f, "", submitCmd, argv, "lease tokens do not authorize")
			if kind == "review-slot" && (!strings.Contains(refusal.Error(), "panel checkout") || strings.Contains(refusal.Error(), "mindspec lease")) {
				t.Fatal("review-slot recovery names lease")
			}
		})
	}
	t.Run("process", func(t *testing.T) {
		f, gate, head, dir := s135TwoSlotFixture(t)
		id := gate + ".r1.R2"
		lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
		f.Must(err)
		v := paneltest.Verdict("APPROVE")
		v.Slot, v.Model, v.ReviewedSHA = "R2", "test-model", head
		file := filepath.Join(dir, "process-payload.json")
		f.Must(os.WriteFile(file, paneltest.Bytes(t, v), 0600))
		refusal := s135AssertCmdRefusal(t, f, "", submitCmd, []string{id, "--lease", lease.Token, "--artifact", file}, "mindspec panel launch 'review' 'R2'")
		if strings.Contains(refusal.Error(), "--token -") || strings.Contains(refusal.Error(), "mindspec lease") {
			t.Fatal("process recovery uses a harness route")
		}
		old := panelLaunchProcessFn
		panelLaunchProcessFn = func(req panellaunch.Request) error { return req.Register(func() (int, error) { return 999999, nil }) }
		defer func() { panelLaunchProcessFn = old }()
		_, line, _ := strings.Cut(refusal.Error(), "\nrecovery: ")
		words := shellWords(t, line)
		_, err = kernelPanelRun(t, panelLaunchCmd, words[3:]...)
		if err == nil || !strings.Contains(err.Error(), "no result") {
			t.Fatalf("recovery did not launch: %v", err)
		}
		events, err := panel.SlotAttempts(dir, 1)
		f.Must(err)
		if len(events["R2"]) != 2 || events["R2"][0].Status != "started" {
			t.Fatal("recovery started no attempt")
		}
	})
}

func TestS135CmdDecisionUnchanged(t *testing.T) {
	for _, route := range []string{"lease", "next-action", "tool"} {
		t.Run(route, func(t *testing.T) {
			f, args := s135SubmitCase(t, "decision")
			s135Runner(t, f)
			if route == "tool" {
				before := kerneltest.Snapshot(t, f)
				raw, _ := json.Marshal(map[string]any{"answer": map[string]string{"option": "fix"}})
				_, err := (commandToolBackend{root: f.Root}).SubmitStep(panel.ToolTarget{Kind: "step", Step: args[0]}, "operator", raw)
				if err == nil {
					t.Fatal("decision accepted through tool")
				}
				if before != kerneltest.Snapshot(t, f) {
					t.Fatal("decision tool wrote state")
				}
				return
			}
			if route == "lease" {
				args = append(args, "--lease", "operator-lease")
			}
			if route == "next-action" {
				out, err := kernel.NextAction(f.State(), false)
				f.Must(err)
				found := false
				for _, d := range out.Decisions {
					if d.Step == args[0] {
						args = append([]string{}, d.Submit[2:]...)
						args[len(args)-1] = "fix"
						found = true
					}
				}
				if !found {
					t.Fatal("decision argv absent")
				}
			}
			_, err := kernelPanelRun(t, submitCmd, args...)
			f.Must(err)
			answer, _, err := kernel.Decode[kernel.DecisionAnswer](f.State().Records[args[0]].Metadata, kernel.KeyAnswer)
			f.Must(err)
			if answer.Option != "fix" {
				t.Fatal("decision answer absent")
			}
		})
	}
}

func TestS135CmdSubmitHygiene(t *testing.T) {
	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge", "decision"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			field := "$.commit"
			if kind == "implement" || kind == "fix" {
				args[len(args)-1] = "/tmp/x"
			} else if kind == "decision" {
				args[len(args)-1] = "/tmp/x"
				field = "$.answer.option"
			} else {
				raw, err := os.ReadFile(args[len(args)-1])
				f.Must(err)
				var value map[string]any
				f.Must(json.Unmarshal(raw, &value))
				value["step"] = "/tmp/x"
				raw, err = json.Marshal(value)
				f.Must(err)
				f.Must(os.WriteFile(args[len(args)-1], raw, 0600))
				field = "$.step"
			}
			s135AssertCmdRefusal(t, f, "", submitCmd, args, field)
		})
	}
}

func TestS135CmdActionLaunchOrder(t *testing.T) {
	f, gate, head, dir := s135TwoSlotFixture(t)
	out, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	actions := map[string]kernel.Action{}
	for _, a := range out.Actions {
		actions[a.Step] = a
	}
	old := panelLaunchProcessFn
	panelLaunchProcessFn = func(req panellaunch.Request) error {
		root, target := attachTarget(t, req.Argv)
		if err := req.Register(func() (int, error) { return 999999, nil }); err != nil {
			return err
		}
		v := paneltest.Verdict("APPROVE")
		v.Model, v.ReviewedSHA, v.Slot = "test-model", head, target.Slot
		return localToolCall(root, target, req.ToolToken, paneltest.Bytes(t, v))
	}
	defer func() { panelLaunchProcessFn = old }()
	for _, slot := range []string{"R1", "R2"} {
		action, ok := actions[gate+".r1."+slot]
		if !ok {
			t.Fatal("review action missing")
		}
		claimOut, err := kernelPanelRun(t, leaseCmd, action.Claim[2:]...)
		f.Must(err)
		if len(strings.Fields(claimOut)) != 3 {
			t.Fatal("review lease printed submission token")
		}
		var launchOut string
		if slot == "R1" {
			if !reflect.DeepEqual(action.Launch[:3], []string{"mindspec", "panel", "checkout"}) {
				t.Fatal("harness has wrong launch verb")
			}
			launchOut, err = kernelPanelRun(t, panelCheckoutCmd, action.Launch[3:]...)
			f.Must(err)
			lines := strings.Split(strings.TrimSpace(launchOut), "\n")
			if len(lines) != 2 {
				t.Fatal("harness dispatch lacks token")
			}
			brief, err := kernelPanelRun(t, panelPromptCmd, action.Brief[3:]...)
			f.Must(err)
			if !strings.Contains(brief, "--token -") || strings.Contains(brief, "--lease") {
				t.Fatal("harness brief has wrong route")
			}
			v := paneltest.Verdict("APPROVE")
			v.Model, v.ReviewedSHA = "test-model", head
			path := filepath.Join(lines[0], "attempt-1", "payload.json")
			f.Must(os.WriteFile(path, paneltest.Bytes(t, v), 0600))
			argv := append([]string{}, action.Submit[2:]...)
			argv[len(argv)-1] = path
			if !strings.Contains(strings.Join(argv, " "), "--token -") || strings.Contains(strings.Join(argv, " "), "--lease") {
				t.Fatal("harness argv has wrong credential")
			}
			_, err = s135RunInput(t, submitCmd, lines[1]+"\n", argv...)
			f.Must(err)
		} else {
			if !reflect.DeepEqual(action.Launch[:3], []string{"mindspec", "panel", "launch"}) || len(action.Submit) != 0 || len(action.Brief) != 0 {
				t.Fatal("process action has wrong verbs")
			}
			_, err = kernelPanelRun(t, panelLaunchCmd, action.Launch[3:]...)
			f.Must(err)
		}
		row := f.State().Records[action.Step]
		if row.Status != "closed" || row.Metadata[kernel.KeyClose] == nil {
			t.Fatal("printed action did not close with receipt")
		}
		latest, err := panel.LatestSubmissions(dir, 1)
		f.Must(err)
		if latest[slot].Attempt != 1 {
			t.Fatal("verdict not bound to action attempt")
		}
	}
	next, err := kernel.NextAction(f.State(), false)
	f.Must(err)
	for _, a := range next.Actions {
		if _, old := actions[a.Step]; old {
			t.Fatal("loop repeats a completed agent submit")
		}
	}
}

func TestS135CmdIdenticalReceiptRetry(t *testing.T) {
	f, gate, head, dir := s135TwoSlotFixture(t)
	id := gate + ".r1.R1"
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	token := paneltest.Dispatch(t, dir, "R1", id, lease.Lease.Generation)
	target := panel.ToolTarget{Kind: "slot", Dir: dir, Spec: f.SpecID, Panel: "review", Round: 1, Slot: "R1", Attempt: 1, Step: id, Generation: lease.Lease.Generation}
	v := paneltest.Verdict("APPROVE")
	v.Model, v.ReviewedSHA = "test-model", head[:7]
	v.Rationale = strings.Repeat("r", 10240) + " /Users/" + "private/source"
	v.InputsRead = []string{"source.go"}
	v.CommandsRun = []panel.CommandRun{{Cmd: "cat /tmp/source", Exit: "0", Tail: "output"}}
	raw := paneltest.Bytes(t, v)
	initial, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Fake.Calls = nil
	f.Fake.Writes = 0
	backend := commandToolBackend{root: f.Root}
	first, err := s135ToolResult(backend, target, token, raw)
	f.Must(err)
	want, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	count := f.Fake.Writes
	for _, state := range []string{"submitted", "closed"} {
		t.Run(state, func(t *testing.T) {
			if state == "submitted" {
				f.Fake.Records = nil
				f.Must(json.Unmarshal(initial, &f.Fake.Records))
				f.Store.ResetIndex()
			}
			again, err := s135ToolResult(backend, target, token, raw)
			f.Must(err)
			if !reflect.DeepEqual(first, again) {
				t.Fatal("identical retry returned another result")
			}
			got, err := json.Marshal(f.Fake.Records)
			f.Must(err)
			if string(got) != string(want) {
				t.Fatal("identical retry did not complete the first result")
			}
		})
	}
	f.Fake.Records = nil
	f.Must(json.Unmarshal(initial, &f.Fake.Records))
	f.Store.ResetIndex()
	f.Fake.Calls = nil
	f.Fake.Writes = 0
	f.Fake.FailWrite = count
	if _, err := s135ToolResult(backend, target, token, raw); err == nil {
		t.Fatal("receipt write failure did not fire")
	}
	if f.State().Records[id].Metadata[kernel.KeyClose] != nil {
		t.Fatal("failed write stored receipt")
	}
	f.Fake.FailWrite = 0
	kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
	again, err := s135ToolResult(backend, target, token, raw)
	f.Must(err)
	if !reflect.DeepEqual(first, again) {
		t.Fatal("resumed result differs")
	}
	got, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	if string(got) != string(want) {
		t.Fatal("resumed store differs from clean run")
	}
}

func s135ToolResult(backend panel.ToolBackend, target panel.ToolTarget, token string, payload []byte) (string, error) {
	call, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": panel.SubmitTool, "arguments": map[string]any{"payload": json.RawMessage(payload)}}})
	var out bytes.Buffer
	err := (panel.ToolServer{Bound: &target, Token: token, Backend: backend}).Serve(bytes.NewReader(append(call, '\n')), &out)
	if err != nil {
		return "", err
	}
	var response struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		return "", err
	}
	if len(response.Result.Content) != 1 {
		return "", fmt.Errorf("missing tool result")
	}
	text := response.Result.Content[0].Text
	if response.Result.IsError {
		return "", fmt.Errorf("%s", text)
	}
	return text, nil
}

func TestS135CmdBriefMode(t *testing.T) {
	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			body, err := kernel.Brief(f.State(), args[0])
			f.Must(err)
			if !strings.Contains(body, "--token -") || !strings.Contains(body, panel.SubmitTool) || strings.Contains(body, "--lease") {
				t.Fatal("harness brief uses wrong route")
			}
			row := f.State().Records[args[0]]
			lease, _, err := kernel.Decode[kernel.LeaseRecord](row.Metadata, kernel.KeyLease)
			f.Must(err)
			lease.ToolBinding = "codex"
			f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyLease, lease)))
			body, err = kernel.Brief(f.State(), args[0])
			f.Must(err)
			if !strings.Contains(body, panel.SubmitTool) || strings.Contains(body, "--token -") || strings.Contains(body, "--lease") || strings.Contains(body, "panel submit") {
				t.Fatal("tool brief uses wrong route")
			}
		})
	}
}

func TestS135CmdStepRefusalParity(t *testing.T) {
	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge"} {
		for _, class := range []string{"hygiene", "schema"} {
			if class == "schema" && (kind == "implement" || kind == "fix") {
				continue
			}
			t.Run(kind+"/"+class, func(t *testing.T) {
				f, args := s135SubmitCase(t, kind)
				s135Runner(t, f)
				token := args[2]
				var raw []byte
				if kind == "implement" || kind == "fix" {
					args[len(args)-1] = "/tmp/x"
					raw, _ = json.Marshal(map[string]string{"step": args[0], "commit": "/tmp/x"})
				} else {
					rawBytes, err := os.ReadFile(args[len(args)-1])
					f.Must(err)
					var value map[string]any
					f.Must(json.Unmarshal(rawBytes, &value))
					if class == "schema" {
						value["unknown"] = true
					} else {
						value["step"] = "/tmp/x"
					}
					raw, err = json.Marshal(value)
					f.Must(err)
					f.Must(os.WriteFile(args[len(args)-1], raw, 0600))
				}
				before := kerneltest.Snapshot(t, f)
				_, verbErr := kernelPanelRun(t, submitCmd, args...)
				_, toolErr := s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, token, raw)
				if verbErr == nil || toolErr == nil || verbErr.Error() != toolErr.Error() {
					t.Fatalf("refusal parity failed: %v / %v", verbErr, toolErr)
				}
				if before != kerneltest.Snapshot(t, f) {
					t.Fatal("refusal stored state")
				}
			})
		}
	}
	t.Run("valid", func(t *testing.T) {
		f, args := s135SubmitCase(t, "implement")
		s135Runner(t, f)
		initial, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		_, err = kernelPanelRun(t, submitCmd, args...)
		f.Must(err)
		want, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		f.Fake.Records = nil
		f.Must(json.Unmarshal(initial, &f.Fake.Records))
		f.Store.ResetIndex()
		raw, _ := json.Marshal(map[string]string{"step": args[0], "commit": args[len(args)-1]})
		_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, args[2], raw)
		f.Must(err)
		got, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		if string(got) != string(want) {
			t.Fatal("tool and verb stored different results")
		}
	})
}

func s135PanelSnapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.WriteString(path)
		b.WriteByte(0)
		b.Write(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestS135CmdTokenStale(t *testing.T) {
	for _, state := range []string{"a-redispatch", "b-landed", "c-ended", "d-released", "e-generation", "f-expired"} {
		t.Run(state, func(t *testing.T) {
			f, gate, head, dir := s135TwoSlotFixture(t)
			id := gate + ".r1.R1"
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			out, err := kernelPanelRun(t, panelCheckoutCmd, "review", "--spec", f.SpecID, "--slot", "R1", "--dispatch")
			f.Must(err)
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2 {
				t.Fatal("missing dispatch token")
			}
			token := lines[1]
			v := paneltest.Verdict("APPROVE")
			v.Model, v.ReviewedSHA = "test-model", head
			payload := paneltest.Bytes(t, v)
			file := filepath.Join(lines[0], "attempt-1", "payload.json")
			f.Must(os.WriteFile(file, payload, 0600))
			target := panel.ToolTarget{Kind: "slot", Dir: dir, Spec: f.SpecID, Panel: "review", Round: 1, Slot: "R1", Attempt: 1, Step: id, Generation: lease.Lease.Generation}
			token2 := ""
			switch state {
			case "a-redispatch":
				out, err = kernelPanelRun(t, panelCheckoutCmd, "review", "--spec", f.SpecID, "--slot", "R1", "--dispatch")
				f.Must(err)
				newer := strings.Split(strings.TrimSpace(out), "\n")
				if len(newer) != 2 {
					t.Fatal("missing attempt-2 token")
				}
				token2 = newer[1]
			case "b-landed":
				row := f.State().Records[gate]
				f.Must(f.Store.SetStatusIf(gate, row.Status, "closed"))
			case "c-ended":
				events, err := panel.SlotAttempts(dir, 1)
				f.Must(err)
				end := events["R1"][0].LaunchRecord
				end.Status = "no_result"
				paneltest.Seed(t, dir, end)
			case "d-released":
				_, err = kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Release: lease.Token}, kernel.LeaseDeps{})
				f.Must(err)
			case "e-generation":
				_, err = kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Take: true, Reason: "replace"}, kernel.LeaseDeps{})
				f.Must(err)
			case "f-expired":
				kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
			}
			if state == "a-redispatch" {
				before := s135PanelSnapshot(t, dir)
				refusal := s135AssertCmdRefusal(t, f, "", panelSubmitCmd, []string{"review", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--lease", lease.Token, "--file", file}, "--token -")
				if !strings.Contains(refusal.Error(), "panel checkout") || strings.Contains(refusal.Error(), "mindspec lease") || before != s135PanelSnapshot(t, dir) {
					t.Fatal("harness panel lease refusal has the wrong recovery or changed the panel")
				}
			}
			for _, route := range []string{"tool", "panel-verb", "step-verb"} {
				t.Run(route, func(t *testing.T) {
					beforeStore := kerneltest.Snapshot(t, f)
					beforePanel := s135PanelSnapshot(t, dir)
					var err error
					switch route {
					case "tool":
						_, err = s135ToolResult(commandToolBackend{root: f.Root}, target, token, payload)
					case "panel-verb":
						_, err = s135RunInput(t, panelSubmitCmd, token+"\n", "review", "--spec", f.SpecID, "--slot", "R1", "--round", "1", "--token", "-", "--file", file)
					case "step-verb":
						_, err = s135RunInput(t, submitCmd, token+"\n", id, "--token", "-", "--artifact", file)
					}
					if err == nil {
						t.Fatal("stale authority accepted")
					}
					if kerneltest.Snapshot(t, f) != beforeStore || s135PanelSnapshot(t, dir) != beforePanel {
						t.Fatal("stale authority changed state")
					}
				})
			}
			if state == "a-redispatch" {
				target.Attempt = 2
				_, err = s135ToolResult(commandToolBackend{root: f.Root}, target, token2, payload)
				f.Must(err)
				if f.State().Records[id].Status != "closed" {
					t.Fatal("attempt-2 server did not store the payload")
				}
			}
		})
	}
}

func TestS135CmdPanelTokenLock(t *testing.T) {
	for _, route := range []string{"panel-verb", "tool"} {
		t.Run(route, func(t *testing.T) {
			f := newLaunchFixture(t)
			out, err := runPanelVerbCmd("checkout", "run", "--slot", "R2", "--dispatch", "--replace")
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2 {
				t.Fatal("missing token")
			}
			v := paneltest.Verdict("APPROVE")
			v.Slot, v.ReviewedSHA = "R2", f.p.ReviewedHeadSHA
			payload := paneltest.Bytes(t, v)
			events, err := panel.SlotAttempts(f.dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			attempt := 0
			for _, e := range events["R2"] {
				if e.Attempt > attempt {
					attempt = e.Attempt
				}
			}
			file := filepath.Join(lines[0], fmt.Sprintf("attempt-%d", attempt), "payload.json")
			if err := os.WriteFile(file, payload, 0600); err != nil {
				t.Fatal(err)
			}
			seen := 0
			defer panel.SetDispositionLockHookForTest(func(e string, held bool) {
				if e == "token-check" {
					seen++
					if !held {
						t.Error("token checked outside disposition lock")
					}
				}
				if held && e != "token-check" && e != "store-read" && e != "store-write" {
					t.Errorf("%s ran under disposition lock", e)
				}
			})()
			if route == "panel-verb" {
				_, err = s135RunInput(t, panelSubmitCmd, lines[1]+"\n", "run", "--slot", "R2", "--round", "1", "--file", file, "--token", "-")
			} else {
				_, err = s135ToolResult(commandToolBackend{root: f.root}, panel.ToolTarget{Kind: "slot", Dir: f.dir, Panel: "run", Slot: "R2", Round: 1, Attempt: attempt}, lines[1], payload)
			}
			if err != nil {
				t.Fatal(err)
			}
			if seen == 0 {
				t.Fatal("missing locked token-check event")
			}
		})
	}
}

func TestS135CmdTokenCrossTarget(t *testing.T) {
	t.Run("step", func(t *testing.T) {
		_, first := s135SubmitCase(t, "implement")
		token := first[2]
		f, args := s135SubmitCase(t, "lens")
		s135Runner(t, f)
		payload, err := os.ReadFile(args[len(args)-1])
		f.Must(err)
		args[2] = "-"
		s135AssertCmdRefusal(t, f, token+"\n", submitCmd, args, "submission token")
		before := kerneltest.Snapshot(t, f)
		_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, token, payload)
		if err == nil || !strings.Contains(err.Error(), "submission token") || before != kerneltest.Snapshot(t, f) {
			t.Fatalf("cross-step tool changed state: %v", err)
		}
	})
	t.Run("slot", func(t *testing.T) {
		f, gate, head, dir := s135TwoSlotFixture(t)
		tokens := map[string]string{}
		generations := map[string]int{}
		for _, slot := range []string{"R1", "R2"} {
			id := gate + ".r1." + slot
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			tokens[slot] = paneltest.Dispatch(t, dir, slot, id, lease.Lease.Generation)
			generations[slot] = lease.Lease.Generation
		}
		v := paneltest.Verdict("APPROVE")
		v.Slot, v.Model, v.ReviewedSHA = "R2", "test-model", head
		payload := paneltest.Bytes(t, v)
		file := filepath.Join(dir, "cross-target.json")
		f.Must(os.WriteFile(file, payload, 0600))
		before := s135PanelSnapshot(t, dir)
		s135AssertCmdRefusal(t, f, tokens["R1"]+"\n", panelSubmitCmd, []string{"review", "--spec", f.SpecID, "--slot", "R2", "--round", "1", "--token", "-", "--file", file}, "submission token")
		target := panel.ToolTarget{Kind: "slot", Dir: dir, Spec: f.SpecID, Panel: "review", Round: 1, Slot: "R2", Attempt: 1, Step: gate + ".r1.R2", Generation: generations["R2"]}
		store := kerneltest.Snapshot(t, f)
		_, err := s135ToolResult(commandToolBackend{root: f.Root}, target, tokens["R1"], payload)
		if err == nil || !strings.Contains(err.Error(), "submission token") || store != kerneltest.Snapshot(t, f) || before != s135PanelSnapshot(t, dir) {
			t.Fatalf("cross-slot tool changed state: %v", err)
		}
	})
}

func TestS135CmdRedispatchProcess(t *testing.T) {
	f, gate, head, dir := s135TwoSlotFixture(t)
	id := gate + ".r1.R2"
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	old := panelLaunchProcessFn
	defer func() { panelLaunchProcessFn = old }()
	var token string
	var target panel.ToolTarget
	panelLaunchProcessFn = func(req panellaunch.Request) error {
		_, target = attachTarget(t, req.Argv)
		token = req.ToolToken
		return req.Register(func() (int, error) { return 999999, nil })
	}
	_, err = kernelPanelRun(t, panelLaunchCmd, "review", "R2", "--spec", f.SpecID)
	if err == nil || !strings.Contains(err.Error(), "no result") {
		t.Fatalf("first launch did not run: %v", err)
	}
	oldToken, oldTarget := token, target
	v := paneltest.Verdict("APPROVE")
	v.Slot, v.Model, v.ReviewedSHA = "R2", "test-model", head
	payload := paneltest.Bytes(t, v)
	file := filepath.Join(dir, "redispatch.json")
	f.Must(os.WriteFile(file, payload, 0600))
	refusal := s135AssertCmdRefusal(t, f, "", panelSubmitCmd, []string{"review", "--spec", f.SpecID, "--slot", "R2", "--round", "1", "--lease", lease.Token, "--file", file}, "mindspec panel launch")
	if strings.Contains(refusal.Error(), "--token -") || strings.Contains(refusal.Error(), "mindspec lease") {
		t.Fatal("process recovery names the wrong route")
	}
	panelLaunchProcessFn = func(req panellaunch.Request) error {
		root, next := attachTarget(t, req.Argv)
		if err := req.Register(func() (int, error) { return 999999, nil }); err != nil {
			return err
		}
		for _, route := range []string{"tool", "panel-verb", "step-verb"} {
			beforeStore, beforePanel := kerneltest.Snapshot(t, f), s135PanelSnapshot(t, dir)
			var err error
			switch route {
			case "tool":
				_, err = s135ToolResult(commandToolBackend{root: f.Root}, oldTarget, oldToken, payload)
			case "panel-verb":
				_, err = s135RunInput(t, panelSubmitCmd, oldToken+"\n", "review", "--spec", f.SpecID, "--slot", "R2", "--round", "1", "--token", "-", "--file", file)
			case "step-verb":
				_, err = s135RunInput(t, submitCmd, oldToken+"\n", id, "--token", "-", "--artifact", file)
			}
			if err == nil || beforeStore != kerneltest.Snapshot(t, f) || beforePanel != s135PanelSnapshot(t, dir) {
				t.Fatalf("old process token accepted on %s: %v", route, err)
			}
		}
		return localToolCall(root, next, req.ToolToken, payload)
	}
	_, line, _ := strings.Cut(refusal.Error(), "\nrecovery: ")
	words := shellWords(t, line)
	_, err = kernelPanelRun(t, panelLaunchCmd, words[3:]...)
	f.Must(err)
	latest, err := panel.LatestSubmissions(dir, 1)
	f.Must(err)
	if latest["R2"].Attempt != 2 || f.State().Records[id].Status != "closed" {
		t.Fatal("recovery did not submit attempt two")
	}
}

func TestS135CmdLeaseLegacyRenew(t *testing.T) {
	for _, flagFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(flagFirst), func(t *testing.T) {
			f, args := s135SubmitCase(t, "lens")
			s135Runner(t, f)
			lease, _, err := kernel.CurrentLease(f.State(), f.State().Records[args[0]])
			f.Must(err)
			// A new holder gives this test the independent lease credential.
			next, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: args[0], Take: true, Reason: "renew syntax"}, kernel.LeaseDeps{})
			f.Must(err)
			argv := []string{args[0], "--renew", next.Token}
			if flagFirst {
				argv = []string{"--renew", next.Token, args[0]}
			}
			_, err = kernelPanelRun(t, leaseCmd, argv...)
			f.Must(err)
			current, _, err := kernel.CurrentLease(f.State(), f.State().Records[args[0]])
			f.Must(err)
			if current.Generation != lease.Generation+1 {
				t.Fatal("legacy renewal changed generation")
			}

		})
	}
}

func TestS135CmdTokenLockScope(t *testing.T) {
	for _, route := range []string{"kernel-gate-slot", "kernel-slot-tool", "step-tool", "step-verb"} {
		t.Run(route, func(t *testing.T) {
			slot := strings.HasPrefix(route, "kernel")
			kind := "implement"
			if slot {
				kind = "review-slot"
			}
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			token := args[2]
			args[2] = "-"
			seen := map[string]int{}
			phaseRead, dispositionRead := false, false
			lockedBD := false
			physical := f.ID(args[0])
			oldHook := f.Fake.Hook
			f.Fake.Hook = func(argv []string) error {
				if lockedBD && len(argv) > 1 && argv[0] == "show" && argv[1] == physical {
					phaseRead = true
				}
				if oldHook != nil {
					return oldHook(argv)
				}
				return nil
			}
			defer func() { f.Fake.Hook = oldHook }()
			allowed := func(event string) bool {
				switch event {
				case "token-check", "store-read", "store-write", "bd:show", "bd:key-read", "bd:update", "bd:create", "bd:dep":
					return true
				}
				return false
			}
			defer phase.SetOperationHookForTest(func(event string, held bool) {
				seen[event]++
				if strings.HasPrefix(event, "bd:") {
					lockedBD = held
				}
				if held && !allowed(event) {
					t.Errorf("%s under phase lock", event)
				}
				if event == "token-check" && (!held || !phaseRead) {
					t.Error("token check ran before phase-lock re-read")
				}
			})()
			defer panel.SetDispositionLockHookForTest(func(event string, held bool) {
				if event == "store-read" && held {
					dispositionRead = true
				}
				phase.ObserveOperation(event)
				if held && !allowed(event) {
					t.Errorf("%s under disposition lock", event)
				}
				if event == "token-check" && (!held || !dispositionRead) {
					t.Error("slot token check ran before disposition-lock re-read")
				}
			})()
			if strings.HasSuffix(route, "tool") {
				target := panel.ToolTarget{Kind: "step", Step: args[0]}
				payload, _ := json.Marshal(map[string]string{"step": args[0], "commit": args[len(args)-1]})
				if slot {
					var err error
					payload, err = os.ReadFile(args[len(args)-1])
					f.Must(err)
					lease, _, err := kernel.CurrentLease(f.State(), f.State().Records[args[0]])
					f.Must(err)
					target = panel.ToolTarget{Kind: "slot", Step: args[0], Dir: filepath.Dir(args[len(args)-1]), Panel: "review", Spec: f.SpecID, Round: 1, Slot: "R1", Attempt: 1, Generation: lease.Generation}
				}
				_, err := s135ToolResult(commandToolBackend{root: f.Root}, target, token, payload)
				f.Must(err)
			} else {
				_, err := s135RunInput(t, submitCmd, token+"\n", args...)
				f.Must(err)
			}
			if seen["token-check"] == 0 {
				t.Fatal("missing token-check")
			}
			if slot {
				for _, event := range []string{"parse", "model", "hygiene", "normalise"} {
					if seen[event] == 0 {
						t.Errorf("missing %s", event)
					}
				}
			}
		})
	}
}

func TestS135CmdIdenticalPanelRetry(t *testing.T) {
	for _, state := range []string{"current", "submitted", "landed"} {
		t.Run(state, func(t *testing.T) {
			f := newLaunchFixture(t)
			dir := filepath.Join(f.root, "review", "retry")
			bead := "local-bead"
			err := panel.Create(dir, panel.CreateInput{BeadID: &bead, Target: "bead/" + bead, Gate: "bead", Round: 1, ReviewedHeadSHA: f.p.ReviewedHeadSHA, SubjectDigest: f.p.SubjectDigest, Roster: f.p.Roster})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "BRIEF.md"), []byte("Review this local fixture.\n"), 0600); err != nil {
				t.Fatal(err)
			}
			landed := false
			oldMeta, oldCheckout, oldKernel := panelSubmitMetadataFn, checkoutReadMetadataFn, panelKernelStateFn
			meta := func(string) (map[string]interface{}, error) {
				value := map[string]interface{}{}
				if landed {
					value["mindspec_landed_review_panel"] = "retry@r1"
				}
				return value, nil
			}
			panelSubmitMetadataFn, checkoutReadMetadataFn = meta, meta
			panelKernelStateFn = func(string, string) (*kernel.State, error) { return nil, nil }
			defer func() {
				panelSubmitMetadataFn, checkoutReadMetadataFn, panelKernelStateFn = oldMeta, oldCheckout, oldKernel
			}()
			out, err := kernelPanelRun(t, panelCheckoutCmd, "retry", "--slot", "R2", "--dispatch")
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if len(lines) != 2 {
				t.Fatal("dispatch did not print token")
			}
			token := lines[1]
			v := paneltest.Verdict("APPROVE")
			v.Slot, v.ReviewedSHA = "R2", f.p.ReviewedHeadSHA[:7]
			v.Rationale = strings.Repeat("r", 10240) + " /Users/" + "private/source"
			v.InputsRead = []string{"source.go"}
			v.CommandsRun = []panel.CommandRun{{Cmd: "cat /tmp/source", Exit: "0", Tail: "output"}}
			if state == "current" {
				v.Status = "draft"
			}
			payload := paneltest.Bytes(t, v)
			file := filepath.Join(lines[0], "attempt-1", "payload.json")
			if err := os.WriteFile(file, payload, 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"retry", "--slot", "R2", "--round", "1", "--token", "-", "--file", file}
			first, err := s135RunInput(t, panelSubmitCmd, token+"\n", args...)
			if err != nil {
				t.Fatal(err)
			}
			target := panel.ToolTarget{Kind: "slot", Dir: dir, Panel: "retry", Slot: "R2", Round: 1, Attempt: 1}
			toolFirst, err := s135ToolResult(commandToolBackend{root: f.root}, target, token, payload)
			if err != nil {
				t.Fatal(err)
			}
			events, err := panel.SlotAttempts(dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			wantEvents := 2
			if state == "current" {
				wantEvents = 1
			}
			if len(events["R2"]) != wantEvents {
				t.Fatal("retry state has the wrong attempt outcome")
			}
			if state == "landed" {
				landed = true
			}
			before := s135PanelSnapshot(t, dir)
			again, err := s135RunInput(t, panelSubmitCmd, token+"\n", args...)
			if err != nil || first != again {
				t.Fatalf("identical CLI retry differs: %v", err)
			}
			toolAgain, err := s135ToolResult(commandToolBackend{root: f.root}, target, token, payload)
			if err != nil || toolFirst != toolAgain || before != s135PanelSnapshot(t, dir) {
				t.Fatalf("identical tool retry differs or wrote state: %v", err)
			}
		})
	}
}

func TestS135CmdDispatchLeaseExpiresAfterRead(t *testing.T) {
	f, gate, _, dir := s135TwoSlotFixture(t)
	id := gate + ".r1.R1"
	lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
	f.Must(err)
	raw, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	f.Must(err)
	reg := panel.Registration{Dir: dir}
	f.Must(json.Unmarshal(raw, &reg.Panel))
	_, _, locked, err := slotDispatchLease(f.Root, reg, "R1")
	f.Must(err)
	kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
	before := kerneltest.Snapshot(t, f)
	beforePanel := s135PanelSnapshot(t, dir)
	called := false
	err = locked(func() error { called = true; return nil })
	if err == nil || !strings.Contains(err.Error(), "mindspec lease") || called {
		t.Fatalf("dispatch used a lease that expired after its first read: %v", err)
	}
	if before != kerneltest.Snapshot(t, f) || beforePanel != s135PanelSnapshot(t, dir) {
		t.Fatal("expired dispatch changed state")
	}
}

func TestS135CmdGateClosesBeforeLock(t *testing.T) {
	f, args := s135SubmitCase(t, "review-slot")
	s135Runner(t, f)
	gate := f.Items[0] + ".review"
	beforePanel := s135PanelSnapshot(t, filepath.Dir(args[len(args)-1]))
	closed := false
	defer phase.SetAcquireAttemptHookForTest(func() {
		if closed {
			return
		}
		closed = true
		row := f.Fake.Records[f.ID(gate)]
		row.Status = "closed"
		f.Fake.Records[row.ID] = row
	})()
	_, err := s135RunInput(t, submitCmd, args[2]+"\n", args[0], "--token", "-", "--artifact", args[len(args)-1])
	if err == nil || !closed {
		t.Fatalf("gate close before the lock was not refused: %v", err)
	}
	row := f.State().Records[args[0]]
	if row.Status == "closed" || row.Metadata[kernel.KeyClose] != nil || row.Metadata[kernel.KeyRecord] != nil {
		t.Fatal("submission changed the slot after its gate closed")
	}
	if beforePanel != s135PanelSnapshot(t, filepath.Dir(args[len(args)-1])) {
		t.Fatal("submission published after its gate closed")
	}
}

func TestS135CmdImplementPayloadHygiene(t *testing.T) {
	for _, kind := range []string{"implement", "fix"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			payload, err := json.Marshal(map[string]string{"step": "/tmp/x", "commit": args[len(args)-1]})
			f.Must(err)
			before := kerneltest.Snapshot(t, f)
			_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, args[2], payload)
			if err == nil || !strings.Contains(err.Error(), "$.step") {
				t.Fatalf("submitted step leaf did not reach hygiene: %v", err)
			}
			if before != kerneltest.Snapshot(t, f) {
				t.Fatal("step hygiene refusal changed state")
			}
		})
	}
}

func TestS135CmdPendingStepRetryAfterExpiry(t *testing.T) {
	f, args := s135SubmitCase(t, "lens")
	s135Runner(t, f)
	lease, _, err := kernel.CurrentLease(f.State(), f.State().Records[args[0]])
	f.Must(err)
	payload, err := os.ReadFile(args[len(args)-1])
	f.Must(err)
	initial, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Fake.Writes = 0
	_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, args[2], payload)
	f.Must(err)
	count := f.Fake.Writes
	want, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	f.Fake.Records = nil
	f.Must(json.Unmarshal(initial, &f.Fake.Records))
	f.Store.ResetIndex()
	f.Fake.Writes, f.Fake.FailWrite = 0, count
	_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, args[2], payload)
	if err == nil || f.State().Records[args[0]].Metadata[kernel.KeyClose] != nil {
		t.Fatal("receipt failure did not leave a pending result")
	}
	f.Fake.FailWrite = 0
	kerneltest.SetClock(t, lease.Expires.Add(time.Second))
	before := kerneltest.Snapshot(t, f)
	var different kernel.LensRecord
	f.Must(json.Unmarshal(payload, &different))
	different.Lenses[0].Lens = "another review scope"
	other, err := json.Marshal(different)
	f.Must(err)
	_, err = s135ToolResult(commandToolBackend{root: f.Root}, panel.ToolTarget{Kind: "step", Step: args[0]}, args[2], other)
	if err == nil || before != kerneltest.Snapshot(t, f) {
		t.Fatal("expired lease accepted another result")
	}
	_, err = s135RunInput(t, submitCmd, args[2]+"\n", args[0], "--token", "-", "--record", args[len(args)-1])
	f.Must(err)
	got, err := json.Marshal(f.Fake.Records)
	f.Must(err)
	if string(got) != string(want) {
		t.Fatal("expired identical retry differs from the no-failure store")
	}
}

func TestS135CmdPublishedSlotRetryAfterExpiry(t *testing.T) {
	for _, route := range []string{"tool", "step-verb"} {
		t.Run(route, func(t *testing.T) {
			f, gate, head, dir := s135TwoSlotFixture(t)
			id := gate + ".r1.R1"
			lease, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			token := paneltest.Dispatch(t, dir, "R1", id, lease.Lease.Generation)
			v := paneltest.Verdict("APPROVE")
			v.Model, v.ReviewedSHA = "test-model", head
			payload := paneltest.Bytes(t, v)
			target := panel.ToolTarget{Kind: "slot", Dir: dir, Spec: f.SpecID, Panel: "review", Slot: "R1", Round: 1, Attempt: 1, Step: id, Generation: lease.Lease.Generation}
			f.Fake.Writes, f.Fake.FailWrite = 0, 1
			_, err = s135ToolResult(commandToolBackend{root: f.Root}, target, token, payload)
			if err == nil || f.State().Records[id].Metadata[kernel.KeyPending] != nil {
				t.Fatal("first write did not fail before the step record")
			}
			latest, err := panel.LatestSubmissions(dir, 1)
			f.Must(err)
			if latest["R1"].Seq != 1 {
				t.Fatal("failed call did not publish its accepted result")
			}
			f.Fake.FailWrite = 0
			kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
			before := kerneltest.Snapshot(t, f)
			beforePanel := s135PanelSnapshot(t, dir)
			v.Rationale = "another result"
			_, err = s135ToolResult(commandToolBackend{root: f.Root}, target, token, paneltest.Bytes(t, v))
			if err == nil || before != kerneltest.Snapshot(t, f) || beforePanel != s135PanelSnapshot(t, dir) {
				t.Fatal("expired published target accepted another result")
			}
			if route == "tool" {
				_, err = s135ToolResult(commandToolBackend{root: f.Root}, target, token, payload)
			} else {
				file := filepath.Join(dir, "retry.json")
				f.Must(os.WriteFile(file, payload, 0600))
				_, err = s135RunInput(t, submitCmd, token+"\n", id, "--token", "-", "--artifact", file)
			}
			f.Must(err)
			row := f.State().Records[id]
			if row.Status != "closed" || row.Metadata[kernel.KeyClose] == nil {
				t.Fatal("expired published retry did not receipt the step")
			}
		})
	}
}

func TestS135ReviewSlotToolBindingRefused(t *testing.T) {
	f, args := s135SubmitCase(t, "review-slot")
	rebindWrite(t, f.Root, ".mindspec/config.yaml", "panel:\n  runners:\n    - family: codex\n      kind: process\n      argv: [codex, exec]\n      prompt: stdin\n      tool_attach: codex\n")
	config.ResetCache()
	s135Runner(t, f)
	before := kerneltest.Snapshot(t, f)
	out, err := kernelPanelRun(t, leaseCmd, args[0], "--take", "--reason", "bound actor", "--tool-binding", "codex")
	if err == nil {
		t.Fatal("review slot tool binding returned success")
	}
	if strings.Contains(out, "-c") {
		t.Fatal("refused lease printed attach settings")
	}
	if kerneltest.Snapshot(t, f) != before {
		t.Fatal("refused binding changed the store")
	}
}
