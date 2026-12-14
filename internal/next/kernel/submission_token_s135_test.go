package kernel_test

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

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
)

func s135Actor(t *testing.T, kind string) (*kerneltest.Fixture, string, kernel.LeaseResult) {
	t.Helper()
	f, id, deps := actorFixture(t)
	if kind != "implement" {
		suffix := map[string]string{"fix": ".r2.fix", "lens": ".r1.lens", "verify": ".r1.verify", "change-judge": ".judge.a1"}[kind]
		id = f.Items[0] + ".review" + suffix
		f.Create(id, f.Items[0]+".review")
	}
	return f, id, leaseActor(t, f, id, deps)
}
func s135Payload(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestS135LeaseToken(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge"} {
		t.Run(kind, func(t *testing.T) {
			f, id, lease := s135Actor(t, kind)
			if lease.Token == "" || lease.SubmissionToken == "" || lease.Token == lease.SubmissionToken || !panel.TokenMatches(lease.SubmissionToken, lease.Lease.SubmissionSHA256) {
				t.Fatal("lease did not mint an independent submission token")
			}
			raw := s135Payload(t, actorRecord(t, f, id))
			if bytes.Contains(raw, []byte(lease.SubmissionToken)) || bytes.Contains(raw, []byte(lease.Token)) {
				t.Fatal("store holds credential bytes")
			}
		})
	}
}

func TestS135SubmitToken(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, bad := range []string{"missing", "other", "no-lease"} {
		t.Run(bad, func(t *testing.T) {
			f, id, lease := s135Actor(t, "implement")
			commit := actorCommit(t, f, "evidence", "proof", "bead/"+f.Items[0])
			token := lease.SubmissionToken
			want := "submission token"
			switch bad {
			case "missing":
				token = ""
			case "other":
				token += "x"
			case "no-lease":
				_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Release: lease.Token}, kernel.LeaseDeps{})
				f.Must(err)
				want = "mindspec lease"
			}
			actorRefusal(t, f, func() error {
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: token, Commit: commit})
				return err
			}, want)
			if bad != "no-lease" {
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
				f.Must(err)
				if actorRecord(t, f, id).Status != "closed" || actorReceipt(t, f, id).Commit != commit {
					t.Fatal("valid submission did not receipt and close")
				}
			}
		})
	}
}

func TestS135AgentKindLeaseRefused(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge", "review-slot"} {
		t.Run(kind, func(t *testing.T) {
			var f *kerneltest.Fixture
			var id string
			var lease kernel.LeaseResult
			if kind == "review-slot" {
				f, id, lease, _ = slotRecordFixture(t)
			} else {
				f, id, lease = s135Actor(t, kind)
			}
			actorRefusal(t, f, func() error {
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Lease: lease.Token})
				return err
			}, "--token -")
		})
	}
}

func TestS135DecisionUnchanged(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"lease", "next-action", "tool"} {
		t.Run(route, func(t *testing.T) {
			f, _, _ := actorFixture(t)
			id := kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix", "halt")
			if route == "tool" {
				actorRefusal(t, f, func() error {
					_, err := kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: id}, "valid", s135Payload(t, map[string]any{"answer": map[string]string{"option": "fix"}}))
					return err
				}, "not an agent step")
				return
			}
			opts := kernel.SubmitOptions{Step: id, Answer: "fix"}
			if route == "lease" {
				opts.Lease = "operator-lease"
			}
			if route == "next-action" {
				out, err := kernel.NextAction(f.State(), false)
				f.Must(err)
				found := false
				for _, d := range out.Decisions {
					if d.Step == id {
						found = true
						if strings.Contains(strings.Join(d.Submit, " "), "--token") {
							t.Fatal("decision action needs token")
						}
					}
				}
				if !found {
					t.Fatal("decision action absent")
				}
			}
			_, err := kernel.Submit(f.State(), opts)
			f.Must(err)
			if actorReceipt(t, f, id).Answer.Option != "fix" || actorRecord(t, f, id).Status != "closed" {
				t.Fatal("answer not recorded")
			}
		})
	}
}

func TestS135SubmitHygiene(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "fix", "lens", "verify", "change-judge", "decision"} {
		t.Run(kind, func(t *testing.T) {
			var f *kerneltest.Fixture
			var id string
			var lease kernel.LeaseResult
			var opts kernel.SubmitOptions
			path := "$.commit"
			if kind == "decision" {
				f, _, _ = actorFixture(t)
				id = kerneltest.OpenDecision(f, f.Items[0]+".review", "reject", 1, "fix")
				opts = kernel.SubmitOptions{Step: id, Answer: "/tmp/x"}
				path = "$.answer.option"
			} else {
				f, id, lease = s135Actor(t, kind)
				opts = kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken}
				if kind == "implement" || kind == "fix" {
					opts.Commit = "/tmp/x"
				} else {
					path = "$.step"
					opts.Payload = s135Payload(t, map[string]string{"step": "/tmp/x"})
				}
			}
			actorRefusal(t, f, func() error { _, err := kernel.Submit(f.State(), opts); return err }, path)
		})
	}
}

func TestS135LensBriefHygiene(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, _, id := lensFixture(t)
	f.Must(f.Store.WriteMetadata(f.Items[0]+".impl.a1", kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, ClaimBase: actorCommand(t, f, "rev-parse", "HEAD")})))
	text, err := kernel.Brief(f.State(), id)
	f.Must(err)
	if !strings.Contains(text, "no absolute home or temporary paths in any string field") {
		t.Fatal("lens brief lacks hygiene rule")
	}
}

func TestS135KernelGateSlot(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, lease, subject := slotRecordFixture(t)
	payload := s135SlotPayload(t, subject)
	file := attemptVerdict(t, f, "R1", string(payload))
	_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Artifact: file})
	f.Must(err)
	row := actorRecord(t, f, id)
	if row.Status != "closed" || actorReceipt(t, f, id).RecordSHA256 == "" {
		t.Fatal("slot has no receipt")
	}
	path, err := kernel.SlotVerdictPath(f.State(), id)
	f.Must(err)
	latest, err := panel.LatestSubmissions(filepath.Dir(filepath.Join(f.Root, path)), 1)
	f.Must(err)
	if latest["R1"].Attempt != 1 {
		t.Fatal("stored verdict not bound to dispatch")
	}
}

func TestS135RedispatchSameLease(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"artifact", "tool"} {
		t.Run(route, func(t *testing.T) {
			f, id, lease, subject := slotRecordFixture(t)
			payload := s135SlotPayload(t, subject)
			file := attemptVerdict(t, f, "R1", string(payload))
			path, err := kernel.SlotVerdictPath(f.State(), id)
			f.Must(err)
			dir := filepath.Dir(filepath.Join(f.Root, path))
			token2 := paneltest.Dispatch(t, dir, "R1", id, lease.Lease.Generation)
			opts := kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Artifact: file}
			if route == "tool" {
				opts = kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Payload: payload, Target: &panel.ToolTarget{Kind: "slot", Step: id, Dir: dir, Panel: "panel", Spec: f.SpecID, Slot: "R1", Round: 1, Attempt: 1, Generation: lease.Lease.Generation}}
			}
			actorRefusal(t, f, func() error { _, err := kernel.Submit(f.State(), opts); return err }, "submission token")
			opts.Token = token2
			opts.Artifact = ""
			opts.Payload = payload
			if opts.Target != nil {
				opts.Target.Attempt = 2
			}
			_, err = kernel.Submit(f.State(), opts)
			f.Must(err)
		})
	}
}

func TestS135LaunchNoLease(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, lease, _ := slotRecordFixture(t)
	if lease.Lease.SubmissionSHA256 != "" {
		t.Fatal("slot lease minted submission token")
	}
	_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Release: lease.Token}, kernel.LeaseDeps{})
	f.Must(err)
	actorRefusal(t, f, func() error { _, err := kernel.SlotLease(f.State(), id); return err }, "mindspec lease")
}

func TestS135ActionLaunchOrder(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	t.Run("implement", func(t *testing.T) {
		f, id, _ := actorFixture(t)
		out, err := kernel.NextAction(f.State(), false)
		f.Must(err)
		for _, a := range out.Actions {
			if a.Step == id {
				if len(a.Launch) != 0 || !strings.Contains(strings.Join(a.Submit, " "), "--token -") {
					t.Fatal("implement action has wrong launch or submit")
				}
				return
			}
		}
		t.Fatal("implement action missing")
	})

	f, id, _, _ := slotRecordFixture(t)
	// Return the actor lease to make the action visible.
	row := actorRecord(t, f, id)
	row.Status = "open"
	delete(row.Metadata, kernel.KeyLease)
	f.Fake.Records[row.ID] = row
	out, err := kernel.NextAction(f.State(), false)
	f.Must(err)
	for _, action := range out.Actions {
		if action.Step != id {
			continue
		}
		if len(action.Claim) == 0 || !strings.Contains(strings.Join(action.Launch, " "), "panel checkout") || !strings.Contains(strings.Join(action.Launch, " "), "--dispatch") || len(action.Brief) == 0 || !strings.Contains(strings.Join(action.Submit, " "), "--token -") {
			t.Fatalf("bad slot action: %+v", action)
		}
		return
	}
	t.Fatal("slot action absent")
}

func TestS135ToolBinding(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"harness", "process", "missing", "codex"} {
		t.Run(kind, func(t *testing.T) {
			f, id, deps := actorFixture(t)
			family := "bound"
			text := "panel:\n  runners:\n    - family: bound\n      kind: " + kind + "\n"
			if kind == "process" {
				text += "      argv: [codex]\n      prompt: stdin\n"
			}
			if kind == "codex" {
				text = "panel:\n  runners:\n    - family: bound\n      kind: process\n      argv: [codex]\n      prompt: stdin\n      tool_attach: codex\n"
			}
			if kind == "missing" {
				family = "absent"
				text = "panel: {}\n"
			}
			put(t, filepath.Join(f.Root, ".mindspec/config.yaml"), text)
			before := kerneltest.Snapshot(t, f)
			result, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, ToolBinding: family}, deps)
			if kind != "codex" {
				if err == nil || !strings.Contains(err.Error(), "tool_attach: codex") {
					t.Fatalf("missing attach accepted: %v", err)
				}
				if kerneltest.Snapshot(t, f) != before {
					t.Fatal("refused binding took a lease")
				}
				return
			}
			f.Must(err)
			if result.Lease.ToolBinding != family || result.SubmissionToken == "" {
				t.Fatal("binding not stored")
			}
			text, err = kernel.Brief(f.State(), id)
			f.Must(err)
			if !strings.Contains(text, panel.SubmitTool) || strings.Contains(text, "--token -") || strings.Contains(text, "--lease") {
				t.Fatal("bound brief uses harness route")
			}
			commit := actorCommit(t, f, "evidence", "proof", "bead/"+f.Items[0])
			_, err = kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: id, Generation: result.Lease.Generation}, result.SubmissionToken, s135Payload(t, map[string]string{"step": id, "commit": commit}))
			f.Must(err)
		})
	}
}

func TestS135BriefMode(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "lens"} {
		t.Run(kind, func(t *testing.T) {
			var f *kerneltest.Fixture
			var id string
			if kind == "implement" {
				f, id, _ = actorFixture(t)
			} else {
				f, _, id = lensFixture(t)
				f.Must(f.Store.WriteMetadata(f.Items[0]+".impl.a1", kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 1, ClaimBase: actorCommand(t, f, "rev-parse", "HEAD")})))
			}
			text, err := kernel.Brief(f.State(), id)
			f.Must(err)
			if !strings.Contains(text, "--token -") || !strings.Contains(text, panel.SubmitTool) || strings.Contains(text, "--lease") {
				t.Fatal("harness brief uses wrong route")
			}
			lease, _, _ := kernel.Decode[kernel.LeaseRecord](f.State().Records[id].Metadata, kernel.KeyLease)
			lease.ToolBinding = "codex"
			f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, lease)))
			text, err = kernel.Brief(f.State(), id)
			f.Must(err)
			if !strings.Contains(text, panel.SubmitTool) || strings.Contains(text, "--token -") || strings.Contains(text, "--lease") {
				t.Fatal("tool brief uses wrong route")
			}
		})
	}
}
func TestS135SubmitArgvMode(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}
	TestS135ActionLaunchOrder(t)
}

func TestS135TokenLockScope(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"kernel-gate-slot", "panel-verb", "slot-tool", "step-tool", "step-verb"} {
		t.Run(route, func(t *testing.T) {
			slotOnly := route == "panel-verb" || route == "slot-tool"
			var f *kerneltest.Fixture
			var id string
			var lease kernel.LeaseResult
			var opts kernel.SubmitOptions
			var target panel.SubmitTarget
			var data []byte
			if slotOnly {
				p := paneltest.New(t)
				target = p.Target()
				data = paneltest.Bytes(t, paneltest.Verdict("APPROVE"))
			} else if route == "kernel-gate-slot" {
				var subject string
				f, id, lease, subject = slotRecordFixture(t)
				opts = kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Artifact: attemptVerdict(t, f, "R1", string(s135SlotPayload(t, subject)))}
			} else {
				f, id, lease = s135Actor(t, "implement")
				opts = kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: actorCommit(t, f, "evidence", "proof", "bead/"+f.Items[0])}
			}
			seen := map[string]int{}
			phaseRead, dispositionRead := false, false
			lockedBD := false
			if f != nil {
				physical := f.ID(id)
				oldHook := f.Fake.Hook
				f.Fake.Hook = func(args []string) error {
					if lockedBD && len(args) > 1 && args[0] == "show" && args[1] == physical {
						phaseRead = true
					}
					if oldHook != nil {
						return oldHook(args)
					}
					return nil
				}
				defer func() { f.Fake.Hook = oldHook }()
			}
			allowed := func(e string) bool {
				switch e {
				case "token-check", "store-read", "store-write", "bd:show", "bd:key-read", "bd:update", "bd:create", "bd:dep":
					return true
				}
				return false
			}
			defer phase.SetOperationHookForTest(func(e string, held bool) {
				seen[e]++
				if strings.HasPrefix(e, "bd:") {
					lockedBD = held
				}
				if held && !allowed(e) {
					t.Errorf("%s under phase lock", e)
				}
				if e == "token-check" && !slotOnly && (!held || !phaseRead) {
					t.Error("token check ran before the phase-lock re-read")
				}
				if slotOnly && held {
					t.Error("non-kernel slot took phase lock")
				}
			})()
			defer panel.SetDispositionLockHookForTest(func(e string, held bool) {
				seen[e]++
				if e == "store-read" && held {
					dispositionRead = true
				}
				phase.ObserveOperation(e)
				if held && !allowed(e) {
					t.Errorf("%s under disposition lock", e)
				}
				if e == "token-check" && (!held || !dispositionRead) {
					t.Error("slot token check ran before disposition-lock re-read")
				}
			})()
			var err error
			switch route {
			case "panel-verb":
				_, err = panel.Submit(target, data, paneltest.Resolve)
			case "slot-tool":
				err = s135ScopeTool(panel.ToolServer{Backend: panel.SlotToolBackend{Resolve: paneltest.Resolve}, Token: target.Token, Bound: &panel.ToolTarget{Kind: "slot", Dir: target.Dir, Spec: target.Spec, Panel: target.Panel, Slot: target.Slot, Round: target.Round, Attempt: 1}}, data)
			case "step-tool":
				err = s135ScopeTool(panel.ToolServer{Backend: s135ScopeBackend{f}, Token: opts.Token, Bound: &panel.ToolTarget{Kind: "step", Step: id}}, s135Payload(t, map[string]string{"step": id, "commit": opts.Commit}))
			default:
				_, err = kernel.Submit(f.State(), opts)
			}
			if err != nil {
				t.Fatal(err)
			}
			if seen["token-check"] == 0 {
				t.Fatal("missing token-check")
			}
			if route == "kernel-gate-slot" {
				for _, e := range []string{"parse", "model", "hygiene", "normalise"} {
					if seen[e] == 0 {
						t.Errorf("missing %s", e)
					}
				}
			}
		})
	}
}

type s135ScopeBackend struct{ f *kerneltest.Fixture }

func (b s135ScopeBackend) SubmitSlot(target panel.ToolTarget, token string, payload json.RawMessage) (any, error) {
	return kernel.Submit(b.f.State(), kernel.SubmitOptions{Step: target.Step, Token: token, Target: &target, Payload: payload})
}
func (b s135ScopeBackend) SubmitStep(target panel.ToolTarget, token string, payload json.RawMessage) (any, error) {
	return kernel.StepToolSubmit(b.f.State(), target, token, payload)
}
func s135ScopeTool(server panel.ToolServer, payload []byte) error {
	call, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": panel.SubmitTool, "arguments": map[string]any{"payload": json.RawMessage(payload)}}})
	var out bytes.Buffer
	if err := server.Serve(bytes.NewReader(append(call, '\n')), &out); err != nil {
		return err
	}
	var response struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		return err
	}
	if response.Result.IsError {
		return fmt.Errorf("%s", response.Result.Content[0].Text)
	}
	return nil
}

func TestS135StepTokenStale(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, state := range []string{"d-released", "e-generation", "f-expired"} {
		for _, route := range []string{"verb", "tool"} {
			t.Run(state+"/"+route, func(t *testing.T) {
				f, id, lease := s135Actor(t, "implement")
				commit := actorCommit(t, f, "evidence", "proof", "bead/"+f.Items[0])
				switch state {
				case "d-released":
					_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Release: lease.Token}, kernel.LeaseDeps{})
					f.Must(err)
				case "e-generation":
					_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Take: true, Reason: "new actor"}, kernel.LeaseDeps{EnsureWorktree: func(_, _, _ string) (string, error) { return f.Root, nil }})
					f.Must(err)
				case "f-expired":
					kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
				}
				actorRefusal(t, f, func() error {
					if route == "tool" {
						_, err := kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: id}, lease.SubmissionToken, s135Payload(t, map[string]string{"step": id, "commit": commit}))
						return err
					}
					_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
					return err
				}, "recovery:")
			})
		}
	}
}

func TestS135StepTokenCrossTarget(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	_, _, tokenA := s135Actor(t, "implement")
	f, gate, other := lensFixture(t)
	leaseActor(t, f, other, kernel.LeaseDeps{})
	payload := s135Payload(t, lensRecordFor(t, f, gate, other, "Review"))
	for _, route := range []string{"verb", "tool"} {
		t.Run(route, func(t *testing.T) {
			actorRefusal(t, f, func() error {
				if route == "tool" {
					_, err := kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: other}, tokenA.SubmissionToken, payload)
					return err
				}
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: other, Token: tokenA.SubmissionToken, Payload: payload})
				return err
			}, "submission token")
		})
	}
}

func TestS135IdenticalStepRetry(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, lease, subject := slotRecordFixture(t)
	v := paneltest.Verdict("APPROVE")
	v.Model = "test-model"
	v.ReviewedSHA = subject[:7]
	v.Rationale = strings.Repeat("r", 10240) + " /Users/" + "private/source"
	v.InputsRead = []string{"source.go"}
	v.CommandsRun = []panel.CommandRun{{Cmd: "cat /tmp/source", Exit: "0", Tail: "output"}}
	payload := paneltest.Bytes(t, v)
	opts := kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Payload: payload}
	_, err := kernel.Submit(f.State(), opts)
	f.Must(err)
	before := kerneltest.Snapshot(t, f)
	_, err = kernel.Submit(f.State(), opts)
	f.Must(err)
	after := kerneltest.Snapshot(t, f)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("identical retry changed store")
	}
}

func s135SlotPayload(t *testing.T, subject string) []byte {
	t.Helper()
	v := paneltest.Verdict("APPROVE")
	v.Model, v.ReviewedSHA = "test-model", subject
	return paneltest.Bytes(t, v)
}

func TestS135StepPayloadCredential(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"submit", "tool"} {
		t.Run(route, func(t *testing.T) {
			f, gate, id := lensFixture(t)
			lease := leaseActor(t, f, id, kernel.LeaseDeps{})
			payload := s135Payload(t, lensRecordFor(t, f, gate, id, lease.SubmissionToken))
			actorRefusal(t, f, func() error {
				var err error
				if route == "tool" {
					_, err = kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: id}, lease.SubmissionToken, payload)
				} else {
					_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Payload: payload})
				}
				if err != nil && strings.Contains(err.Error(), lease.SubmissionToken) {
					t.Fatal("error contains credential bytes")
				}
				return err
			}, "payload must not contain the submission credential")
		})
	}
}

func TestS135KernelPanelRetry(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, changes := range []int{1, 16} {
		t.Run(fmt.Sprint(changes), func(t *testing.T) {
			f, id, lease, subject := slotRecordFixture(t)
			siblingID := strings.TrimSuffix(id, "R1") + "R2"
			if _, ok := f.State().Records[siblingID]; !ok {
				f.Create(siblingID, f.Items[0]+".review")
			}
			sibling, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: siblingID}, kernel.LeaseDeps{})
			f.Must(err)
			path, err := kernel.SlotVerdictPath(f.State(), id)
			f.Must(err)
			dir := filepath.Dir(filepath.Join(f.Root, path))
			before := kerneltest.Snapshot(t, f)
			writes, calls := f.Fake.Writes, 0
			undo := phase.SetAcquireAttemptHookForTest(func() {
				calls++
				if calls <= changes {
					paneltest.Dispatch(t, dir, "R2", siblingID, sibling.Lease.Generation)
				}
			})
			defer undo()
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Payload: s135SlotPayload(t, subject)})
			undo()
			if changes == 1 {
				f.Must(err)
				if actorRecord(t, f, id).Status != "closed" || actorReceipt(t, f, id).Generation != lease.Lease.Generation {
					t.Fatal("retry did not close with a receipt")
				}
			} else {
				if err == nil || !strings.HasSuffix(err.Error(), "recovery: submit the same result again") {
					t.Fatalf("retry recovery: %v", err)
				}
				if f.Fake.Writes != writes || kerneltest.Snapshot(t, f) != before {
					t.Fatal("failed retries left a partial write")
				}
				latest, e := panel.LatestSubmissions(dir, 1)
				if e != nil || latest["R1"].Seq != 0 {
					t.Fatal("failed retries published a verdict")
				}
				if _, e := os.Stat(filepath.Join(dir, "R1-round-1.json")); !os.IsNotExist(e) {
					t.Fatal("failed retries left a verdict file")
				}
			}
			if calls != changes+1 && changes == 1 || calls != 16 && changes == 16 {
				t.Fatalf("wrong retry bound: %d", calls)
			}
		})
	}
}

func TestS135NoWriteRetryAuthority(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, route := range []string{"submit", "tool"} {
		t.Run(route, func(t *testing.T) {
			f, id, lease := s135Actor(t, "implement")
			commit := actorCommit(t, f, "proof.json", "{}", "bead/"+f.Items[0])
			_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit})
			f.Must(err)
			actorRefusal(t, f, func() error {
				if route == "tool" {
					_, err = kernel.StepToolSubmit(f.State(), panel.ToolTarget{Kind: "step", Step: id}, "", s135Payload(t, map[string]string{"step": id, "commit": commit}))
				} else {
					_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Commit: commit})
				}
				return err
			}, "submission token")
		})
	}
}

func TestS135SubmissionTargetAuthority(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, field := range []string{"step", "generation"} {
		t.Run(field, func(t *testing.T) {
			f, id, lease := s135Actor(t, "implement")
			commit := actorCommit(t, f, "evidence", "proof", "bead/"+f.Items[0])
			target := panel.ToolTarget{Kind: "step", Step: id, Generation: lease.Lease.Generation}
			want := "payload target differs from the step\nrecovery: set the payload target to the leased step, then run the submit command again"
			if field == "step" {
				target.Step = id + ".a2"
			} else {
				target.Generation++
				want = "submission target is no longer current\nrecovery: " + kernel.SubmissionRecovery(f.State(), id)
			}
			before := kerneltest.Snapshot(t, f)
			_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit, Target: &target})
			if err == nil || err.Error() != want {
				t.Fatalf("want %q refusal, got %v", want, err)
			}
			if kerneltest.Snapshot(t, f) != before {
				t.Fatal("target refusal changed the store")
			}
			target.Step, target.Generation = id, lease.Lease.Generation
			_, err = kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Commit: commit, Target: &target})
			f.Must(err)
			if actorRecord(t, f, id).Status != "closed" || actorReceipt(t, f, id).Commit != commit {
				t.Fatal("corrected target did not close with its receipt")
			}
		})
	}
}
