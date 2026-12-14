package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func tokenSubmitFixture(t *testing.T) (SubmitTarget, []byte, SubmitResolver) {
	t.Helper()
	target, data, resolve := submitFixture(t)
	token, hash, err := MintToken()
	if err != nil {
		t.Fatal(err)
	}
	target.Token = token
	event := submitLaunch(1, 1, "dispatched")
	event.TokenSHA256 = hash
	seedTestRecords(t, target.Dir, event)
	return target, data, resolve
}

func tokenToolTarget(t SubmitTarget) ToolTarget {
	return ToolTarget{Kind: "slot", Dir: t.Dir, Spec: t.Spec, Panel: t.Panel, Slot: t.Slot, Round: t.Round, Attempt: 1}
}

func assertTokenNoChange(t *testing.T, dir string, call func() error, text string) {
	t.Helper()
	before, err := toolStoreSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = call()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Fatalf("wanted %q refusal, got %v", text, err)
	}
	after, err := toolStoreSnapshot(dir)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("refusal changed the store")
	}
}

func TestS135DispatchToken(t *testing.T) {
	target, _, _ := tokenSubmitFixture(t)
	events, err := SlotAttempts(target.Dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	start := events["R1"][0]
	if !TokenMatches(target.Token, start.TokenSHA256) || target.Token == start.TokenSHA256 {
		t.Fatal("dispatch does not store a token digest")
	}
	files, err := toolStoreSnapshot(target.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(bytes.Join(files, nil), []byte(target.Token)) {
		t.Fatal("dispatch stored token bytes")
	}
}

func TestS135PanelSubmitToken(t *testing.T) {
	for _, dispatched := range []bool{false, true} {
		for _, kind := range []string{"harness", "process"} {
			t.Run(fmt.Sprintf("%t/%s", dispatched, kind), func(t *testing.T) {
				target, data, resolve := submitFixture(t)
				if dispatched {
					event := submitLaunch(1, 1, "dispatched")
					_, event.TokenSHA256, _ = MintToken()
					seedTestRecords(t, target.Dir, event)
				}
				base := resolve
				resolve = func(p Panel, r RosterSlot) (SubmitResolution, error) {
					v, e := base(p, r)
					v.RunnerKind = kind
					return v, e
				}
				expected := "--token -"
				if kind == "process" {
					expected = "mindspec panel launch"
				}
				assertTokenNoChange(t, target.Dir, func() error { _, e := Submit(target, data, resolve); return e }, expected)
			})
		}
	}
}

func TestS135TokenCrossTarget(t *testing.T) {
	target, token, data, backend := toolFixture(t)
	other, _, payload := toolOtherSlot(t, target, data)
	for _, route := range []string{"tool", "verb"} {
		t.Run(route, func(t *testing.T) {
			assertTokenNoChange(t, target.Dir, func() error {
				if route == "tool" {
					_, err := backend.SubmitSlot(other, token, payload)
					return err
				}
				_, err := Submit(SubmitTarget{Dir: other.Dir, Spec: other.Spec, Panel: other.Panel, Slot: other.Slot, Round: other.Round, Token: token}, payload, backend.Resolve)
				return err
			}, "submission token")
		})
	}
}

func TestS135TokenStale(t *testing.T) {
	for _, state := range []string{"a-new-attempt", "b-landed", "c-ended"} {
		for _, route := range []string{"tool", "verb"} {
			t.Run(state+"/"+route, func(t *testing.T) {
				target, data, resolve := tokenSubmitFixture(t)
				token2, hash2, err := MintToken()
				if err != nil {
					t.Fatal(err)
				}
				switch state {
				case "a-new-attempt":
					event := submitLaunch(1, 2, "dispatched")
					event.TokenSHA256 = hash2
					seedTestRecords(t, target.Dir, event)
				case "b-landed":
					base := resolve
					resolve = func(p Panel, r RosterSlot) (SubmitResolution, error) {
						v, e := base(p, r)
						v.Landed = true
						return v, e
					}
				case "c-ended":
					seedTestRecords(t, target.Dir, submitLaunch(1, 1, "no_result"))
				}
				assertTokenNoChange(t, target.Dir, func() error {
					if route == "tool" {
						_, e := (SlotToolBackend{Resolve: resolve}).SubmitSlot(tokenToolTarget(target), target.Token, data)
						return e
					}
					_, e := Submit(target, data, resolve)
					return e
				}, map[string]string{"a-new-attempt": "submission", "b-landed": "landed", "c-ended": "submission"}[state])
				if state == "a-new-attempt" {
					target.Token, target.Attempt = token2, 2
					tt := tokenToolTarget(target)
					tt.Attempt = 2
					if _, err := (SlotToolBackend{Resolve: resolve}).SubmitSlot(tt, token2, data); err != nil {
						t.Fatal("current server refused:", err)
					}
				}
			})
		}
	}
}

func TestS135IdenticalRetry(t *testing.T) {
	for _, route := range []string{"tool", "verb"} {
		for _, state := range []string{"current", "submitted", "landed"} {
			t.Run(route+"/"+state, func(t *testing.T) {
				target, data, resolve := tokenSubmitFixture(t)
				v, _ := ParseVerdictV2(data)
				v.ReviewedSHA = v.ReviewedSHA[:7]
				v.Rationale = strings.Repeat("r", 10240) + " /Users/" + "private/source"
				v.InputsRead = []string{"source.go"}
				v.CommandsRun = []CommandRun{{Cmd: "cat /tmp/source", Exit: "0", Tail: "output"}}
				if state == "current" {
					v.Status = "draft"
				}
				data = mustMarshal(t, v)
				base := resolve
				landed := false
				resolve = func(p Panel, r RosterSlot) (SubmitResolution, error) {
					e, err := base(p, r)
					e.Landed = landed
					e.ResolveSHA = func(string) (string, error) { return strings.Repeat("a", 40), nil }
					return e, err
				}
				call := func() (SubmissionRecord, error) {
					if route == "tool" {
						r, e := (SlotToolBackend{Resolve: resolve}).SubmitSlot(tokenToolTarget(target), target.Token, data)
						if e != nil {
							return SubmissionRecord{}, e
						}
						return r.(SubmissionRecord), nil
					}
					return Submit(target, data, resolve)
				}
				first, err := call()
				if err != nil {
					t.Fatal(err)
				}
				before, _ := toolStoreSnapshot(target.Dir)
				if state == "landed" {
					landed = true
				}
				second, err := call()
				if err != nil || !reflect.DeepEqual(first, second) {
					t.Fatalf("retry differs: %v", err)
				}
				after, _ := toolStoreSnapshot(target.Dir)
				if !reflect.DeepEqual(before, after) {
					t.Fatal("retry wrote another result")
				}
			})
		}
	}
}

func TestS135RefusalParity(t *testing.T) {
	for _, field := range []string{"schema", "model", "reviewed_sha"} {
		t.Run(field, func(t *testing.T) {
			target, data, resolve := tokenSubmitFixture(t)
			var v map[string]any
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			v[field] = "wrong"
			raw := mustMarshal(t, v)
			before, _ := toolStoreSnapshot(target.Dir)
			_, verbErr := Submit(target, raw, resolve)
			_, toolErr := (SlotToolBackend{Resolve: resolve}).SubmitSlot(tokenToolTarget(target), target.Token, raw)
			if verbErr == nil || toolErr == nil || verbErr.Error() != toolErr.Error() {
				t.Fatalf("different refusals: %v / %v", verbErr, toolErr)
			}
			after, _ := toolStoreSnapshot(target.Dir)
			if !reflect.DeepEqual(before, after) {
				t.Fatal("refusal wrote state")
			}
			first, err := Submit(target, data, resolve)
			if err != nil {
				t.Fatal(err)
			}
			got, err := (SlotToolBackend{Resolve: resolve}).SubmitSlot(tokenToolTarget(target), target.Token, data)
			if err != nil || !reflect.DeepEqual(first, got) {
				t.Fatalf("valid result differs: %v", err)
			}
		})
	}
}

func TestS135SlotPromptMode(t *testing.T) {
	for _, kind := range []string{"process", "harness"} {
		t.Run(kind, func(t *testing.T) {
			text := RenderSlotPrompt(PromptInput{Kind: kind, Attempt: 1, SlotDir: t.TempDir(), LeaseStep: "step"})
			if strings.Contains(text, "--lease") || strings.Contains(text, "output channel") || !strings.Contains(text, SubmitTool) {
				t.Fatal("incorrect submit route:", text)
			}
			if strings.Contains(text, "--token -") != (kind == "harness") {
				t.Fatal("mode has wrong token route")
			}
		})
	}
}

func TestS135SlotBriefMode(t *testing.T) {
	for _, kind := range []string{"process", "harness"} {
		t.Run(kind, func(t *testing.T) {
			brief := BriefRegions{Conduct: []BriefRule{{ID: "panel.submit", Replacement: "old output channel"}}}.authored()
			text := RenderSlotPrompt(PromptInput{Brief: brief, Kind: kind, Attempt: 1, SlotDir: t.TempDir()})
			if strings.Contains(text, "output channel") || strings.Contains(text, "--lease") {
				t.Fatal("obsolete route in brief")
			}
			if kind == "process" && strings.Contains(text, "panel submit") {
				t.Fatal("tool brief names verb")
			}
		})
	}
}

func TestS135PanelTokenLock(t *testing.T) {
	target, data, resolve := tokenSubmitFixture(t)
	seen := false
	defer SetDispositionLockHookForTest(func(event string, held bool) {
		if event == "token-check" {
			seen = true
			if !held {
				t.Error("token checked outside lock")
			}
		}
		if held && event != "token-check" && event != "store-read" && event != "store-write" {
			t.Errorf("%s ran under lock", event)
		}
	})()
	if _, err := Submit(target, data, resolve); err != nil {
		t.Fatal(err)
	}
	if !seen {
		t.Fatal("no token check observed")
	}
	if _, err := os.Stat(filepath.Join(target.Dir, "R1-round-1.json")); err != nil {
		t.Fatal(err)
	}
}

func TestS135RecoverLedgerCompatibility(t *testing.T) {
	t.Run("read", func(t *testing.T) {
		target, data, resolve := tokenSubmitFixture(t)
		r, err := Submit(target, data, resolve)
		if err != nil {
			t.Fatal(err)
		}
		r.Via, r.Seq = "recover", 2
		rawAppendSubmitTest(t, target.Dir, r)
		lines, err := ReadLedger(target.Dir)
		if err != nil {
			t.Fatalf("stored recover row is unreadable: %v", err)
		}
		var stored SubmissionRecord
		if err := json.Unmarshal(lines[len(lines)-1], &stored); err != nil || stored.Via != "recover" {
			t.Fatalf("recover row lost: %v", err)
		}
	})
	t.Run("write", func(t *testing.T) {
		target, data, resolve := tokenSubmitFixture(t)
		target.Via = "recover"
		assertTokenNoChange(t, target.Dir, func() error { _, err := Submit(target, data, resolve); return err }, "invalid submission source")
	})
}
