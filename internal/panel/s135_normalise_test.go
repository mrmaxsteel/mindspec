package panel

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func s135Stored(t *testing.T, edit func(*VerdictV2)) (VerdictV2, []byte) {
	t.Helper()
	target, data, resolve := authorisedSubmitFixture(t)
	v, err := ParseVerdictV2(data)
	if err != nil {
		t.Fatal(err)
	}
	edit(&v)
	data = mustMarshal(t, v)
	receipt, err := Submit(target, data, resolve)
	if err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(target.Dir, "R1-round-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if receipt.FileSHA256 != findingHash(stored) {
		t.Fatal("receipt does not bind the stored bytes")
	}
	v, err = ParseVerdictV2(stored)
	if err != nil {
		t.Fatalf("stored verdict does not parse: %v", err)
	}
	if err := HygienePredicate(stored); err != nil {
		t.Fatal(err)
	}
	return v, stored
}

func TestS135Slim(t *testing.T) {
	v, raw := s135Stored(t, func(v *VerdictV2) {
		v.Verdict = "REQUEST_CHANGES"
		index := 99
		v.ConcreteChangesRequired = []ChangeRequired{{Text: "fix the observed failure", Basis: "executed", Command: &index}}
		v.InputsRead = []string{"source.go", "/tmp/input"}
		for i := 0; i < 100; i++ {
			v.CommandsRun = append(v.CommandsRun, CommandRun{Cmd: strings.Repeat("c", 4096), Exit: json.Number(fmt.Sprint(i % 2)), Tail: strings.Repeat("t", 4096)})
		}
	})
	if bytes.Contains(raw, []byte(`"inputs_read"`)) || len(v.CommandsRun) != 100 {
		t.Fatal("inputs or commands were stored incorrectly")
	}
	for i, cmd := range v.CommandsRun {
		if cmd.Tail != "" || len(cmd.Cmd) > 160 || !utf8.ValidString(cmd.Cmd) || !strings.HasSuffix(cmd.Cmd, truncationMarker) || cmd.Exit.String() != fmt.Sprint(i%2) {
			t.Fatalf("command %d was not slimmed: cmd bytes=%d, tail bytes=%d, exit=%s", i, len(cmd.Cmd), len(cmd.Tail), cmd.Exit)
		}
	}
	for _, bad := range []string{"tail", "empty changes"} {
		t.Run(bad, func(t *testing.T) {
			target, data, resolve := authorisedSubmitFixture(t)
			v, _ := ParseVerdictV2(data)
			if bad == "tail" {
				v.CommandsRun = []CommandRun{{Cmd: "test", Exit: "1", Tail: strings.Repeat("x", 4097)}}
			} else {
				v.Verdict = "REQUEST_CHANGES"
			}
			if _, err := Submit(target, mustMarshal(t, v), resolve); err == nil {
				t.Fatal("invalid payload was accepted before slimming")
			}
			if len(verdictRecords(t, target.Dir)) != 0 {
				t.Fatal("invalid payload wrote a record")
			}
		})
	}
}

func TestS135CapUTF8(t *testing.T) {
	for _, kind := range []string{"APPROVE", "VOID"} {
		for _, prefix := range []int{487, 499} {
			t.Run(fmt.Sprintf("%s/%d", kind, prefix), func(t *testing.T) {
				v, _ := s135Stored(t, func(v *VerdictV2) {
					v.Verdict = kind
					if kind == "VOID" {
						reason := "no result"
						v.VoidReason = &reason
					}
					v.Rationale = strings.Repeat("a", prefix) + "界" + strings.Repeat("b", 10240-prefix-3)
					v.CommandsRun = []CommandRun{{Cmd: strings.Repeat("a", 147) + "界" + strings.Repeat("b", 100), Exit: "0", Tail: ""}}
				})
				end := 488
				if prefix == 487 {
					end = 487
				}
				if v.Rationale != strings.Repeat("a", end)+truncationMarker || len(v.Rationale) > 500 || !utf8.ValidString(v.Rationale) {
					t.Fatalf("rationale cap split a rune or exceeded 500 bytes: %q", v.Rationale)
				}
				if v.CommandsRun[0].Cmd != strings.Repeat("a", 147)+truncationMarker {
					t.Fatal("command cap split a rune")
				}
			})
		}
	}
}

func TestS135RedactBeforeCap(t *testing.T) {
	v, _ := s135Stored(t, func(v *VerdictV2) {
		v.Rationale = strings.Repeat("a", 490) + "/Users/" + strings.Repeat("x", 300)
		v.CommandsRun = []CommandRun{{Cmd: strings.Repeat("c", 150) + "/tmp/" + strings.Repeat("x", 300), Exit: "0", Tail: ""}}
		v.Findings = []string{"read /tmp/source"}
	})
	if v.Rationale != strings.Repeat("a", 490)+"<path>" || v.CommandsRun[0].Cmd != strings.Repeat("c", 150)+"<path>" || v.Findings[0] != "read <path>" {
		t.Fatal("redaction did not run on full text before the cap")
	}
}

func TestS135HardBlockWhole(t *testing.T) {
	for _, kind := range []string{"APPROVE", "VOID"} {
		t.Run(kind, func(t *testing.T) {
			v, _ := s135Stored(t, func(v *VerdictV2) {
				v.Verdict, v.HardBlock, v.Rationale = kind, true, strings.Repeat("r", 10240)
				if kind == "VOID" {
					reason := "no result"
					v.VoidReason = &reason
				}
			})
			if v.Rationale != strings.Repeat("r", 10240) {
				t.Fatal("hard block rationale was capped")
			}
		})
	}
}

func TestS135FindingIdentity(t *testing.T) {
	for _, kind := range []string{"REQUEST_CHANGES", "REJECT"} {
		t.Run(kind, func(t *testing.T) {
			var payload FindingVerdict
			v, _ := s135Stored(t, func(v *VerdictV2) {
				v.Verdict = kind
				v.Rationale = strings.Repeat("r", 10240) + " see /tmp/source"
				if kind == "REQUEST_CHANGES" {
					v.ConcreteChangesRequired = []ChangeRequired{{Text: strings.Repeat("f", 10240) + " /tmp/finding", Basis: "traced"}, {Text: "ordinary", Basis: "hypothesis"}}
				}
				payload = v.FindingVerdict()
			})
			if v.Rationale != RedactFindingPaths(payload.Rationale) {
				t.Fatal("blocking rationale was shortened")
			}
			if kind == "REJECT" {
				return
			}
			before, err := Findings(payload)
			if err != nil {
				t.Fatal(err)
			}
			after, err := Findings(v.FindingVerdict())
			if err != nil || !reflect.DeepEqual(before, after) || after[1].SHA256 != findingHash([]byte("ordinary")) {
				t.Fatalf("item identity changed: %v", err)
			}
			for i, item := range v.ConcreteChangesRequired {
				if item.Text != RedactFindingPaths(payload.ConcreteChangesRequired[i]) {
					t.Fatal("change list was shortened")
				}
			}
			listBefore, err := SlotFinding(payload)
			if err != nil {
				t.Fatal(err)
			}
			listAfter, err := SlotFinding(v.FindingVerdict())
			if err != nil || listAfter != listBefore {
				t.Fatal("ordered list identity changed")
			}
		})
	}
}

func TestS135RedactIdempotent(t *testing.T) {
	for _, text := range []string{"/tmp/one /Users/", "`/tmp/quoted` '<path>' /tmp/x\ny", "plain text", "<path>/tmp/nested /tmp//Users/"} {
		once := RedactFindingPaths(text)
		if RedactFindingPaths(once) != once || strings.Contains(once, "/tmp/") || strings.Contains(once, "/Users/") {
			t.Fatalf("redaction is not stable: %q -> %q", text, once)
		}
	}
}

func TestS135StoredNormalise(t *testing.T) {
	for _, route := range []string{"read", "submit"} {
		t.Run(route, func(t *testing.T) {
			target, data, resolve := authorisedSubmitFixture(t)
			v, err := ParseVerdictV2(data)
			if err != nil {
				t.Fatal(err)
			}
			v.Rationale = strings.Repeat("r", 10240) + " /tmp/source"
			v.InputsRead = []string{"source.go"}
			v.CommandsRun = []CommandRun{{Cmd: "/tmp/source " + strings.Repeat("c", 4000), Exit: "0", Tail: strings.Repeat("t", 4096)}}
			data = mustMarshal(t, v)
			if route == "submit" {
				receipt, err := SubmitStored(target, data, resolve)
				if err != nil {
					t.Fatal(err)
				}
				data, err = os.ReadFile(filepath.Join(target.Dir, "R1-round-1.json"))
				if err != nil || receipt.FileSHA256 != findingHash(data) {
					t.Fatalf("stored bytes do not match receipt: %v", err)
				}
				v = VerdictV2{}
				if err := json.Unmarshal(data, &v); err != nil {
					t.Fatal(err)
				}
			} else {
				v, err = ParseStoredVerdictV2(data)
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(v.Rationale) > 500 || len(v.InputsRead) != 0 || len(v.CommandsRun[0].Cmd) > 160 || v.CommandsRun[0].Tail != "" || strings.Contains(v.CommandsRun[0].Cmd, "/tmp/") {
				t.Fatal("stored verdict bypassed normalisation")
			}
		})
	}
}

func TestS135RoundStoredLimit(t *testing.T) {
	for _, source := range []string{"file", "record"} {
		t.Run(source, func(t *testing.T) {
			target, _, _ := authorisedSubmitFixture(t)
			data := bytes.Repeat([]byte(" "), MaxStoredVerdictBytes+1)
			var records map[string][]byte
			if source == "file" {
				if err := os.WriteFile(filepath.Join(target.Dir, "R1-round-1.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				records = map[string][]byte{"R1-round-1.json": data}
			}
			_, err := RoundVerdictBytes(target.Dir, 1, records)
			if err == nil || !strings.Contains(err.Error(), "stored verdict exceeds") {
				t.Fatalf("round read bypassed the stored limit: %v", err)
			}
		})
	}
}

func TestS135StoredIdempotent(t *testing.T) {
	for _, kind := range []string{"APPROVE", "REQUEST_CHANGES"} {
		t.Run(kind, func(t *testing.T) {
			target, data, resolve := authorisedSubmitFixture(t)
			v, err := ParseVerdictV2(data)
			if err != nil {
				t.Fatal(err)
			}
			v.Verdict, v.Rationale = kind, strings.Repeat("/tmp/ ", 70000)
			v.InputsRead = []string{"source.go"}
			v.CommandsRun = []CommandRun{{Cmd: "/tmp/source " + strings.Repeat("c", 4000), Exit: "0", Tail: "output"}}
			if kind == "REQUEST_CHANGES" {
				v.ConcreteChangesRequired = []ChangeRequired{{Text: "inspect /tmp/source", Basis: "traced"}}
			}
			receipt, err := Submit(target, mustMarshal(t, v), resolve)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := os.ReadFile(filepath.Join(target.Dir, "R1-round-1.json"))
			if err != nil {
				t.Fatal(err)
			}
			if kind == "REQUEST_CHANGES" && len(stored) <= MaxVerdictBytes {
				t.Fatal("stored fixture does not cross the incoming limit")
			}
			again, warnings, err := NormaliseStoredVerdict(stored, nil)
			if err != nil || len(warnings) != 0 || !bytes.Equal(stored, again) || receipt.FileSHA256 != findingHash(again) {
				t.Fatalf("normalisation changed stored bytes or their receipt hash: %v", err)
			}
			retry, err := SubmitStored(target, stored, resolve)
			if err != nil || retry.Seq != receipt.Seq || retry.FileSHA256 != receipt.FileSHA256 {
				t.Fatalf("stored retry changed the receipt: %v", err)
			}
		})
	}
}

func s135Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false")
	data, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, data)
	}
	return strings.TrimSpace(string(data))
}

// s135AmbiguousCommits computes a prefix collision, then writes only the two
// colliding objects. The local repository has no remote and uses no live data.
func s135AmbiguousCommits(t *testing.T, root, tree string) (string, string) {
	t.Helper()
	seen := map[string]string{}
	for i := 0; i < 1000000; i++ {
		body := fmt.Sprintf("tree %s\nauthor Test <test@example.invalid> 0 +0000\ncommitter Test <test@example.invalid> 0 +0000\n\ncommit %d\n", tree, i)
		object := fmt.Sprintf("commit %d\x00%s", len(body), body)
		sha := fmt.Sprintf("%x", sha1.Sum([]byte(object)))
		prefix := sha[:7]
		if other, ok := seen[prefix]; ok {
			for _, content := range []string{object, other} {
				id := fmt.Sprintf("%x", sha1.Sum([]byte(content)))
				var compressed bytes.Buffer
				w := zlib.NewWriter(&compressed)
				if _, err := w.Write([]byte(content)); err != nil {
					t.Fatal(err)
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				name := filepath.Join(root, ".git", "objects", id[:2], id[2:])
				if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, compressed.Bytes(), 0644); err != nil {
					t.Fatal(err)
				}
			}
			return prefix, sha
		}
		seen[prefix] = object
	}
	t.Fatal("could not create a local ambiguous commit prefix")
	return "", ""
}

func TestS135ShortSHA(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(fmt.Sprint(ambiguous), func(t *testing.T) {
			target, data, resolve := authorisedSubmitFixture(t)
			root := filepath.Dir(target.Dir)
			s135Git(t, root, "init", "-q")
			s135Git(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "initial")
			sha := s135Git(t, root, "rev-parse", "HEAD")
			p := load(target.Dir).Panel
			p.ReviewedHeadSHA = sha
			if err := WriteSnapshot(target.Dir, p); err != nil {
				t.Fatal(err)
			}
			v, _ := ParseVerdictV2(data)
			v.ReviewedSHA = sha[:7]
			if ambiguous {
				v.ReviewedSHA, p.ReviewedHeadSHA = s135AmbiguousCommits(t, root, s135Git(t, root, "rev-parse", "HEAD^{tree}"))
				if err := WriteSnapshot(target.Dir, p); err != nil {
					t.Fatal(err)
				}
			}
			baseResolver := resolve
			resolve = func(p Panel, slot RosterSlot) (SubmitResolution, error) {
				effective, err := baseResolver(p, slot)
				effective.ResolveSHA = func(short string) (string, error) {
					cmd := exec.Command("git", "-C", root, "rev-parse", "--verify", short+"^{commit}")
					cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false")
					full, err := cmd.Output()
					return strings.TrimSpace(string(full)), err
				}
				return effective, err
			}
			_, err := Submit(target, mustMarshal(t, v), resolve)
			if ambiguous {
				if err == nil || !strings.Contains(err.Error(), "unambiguous") || len(verdictRecords(t, target.Dir)) != 0 {
					t.Fatalf("ambiguous prefix accepted or wrong refusal: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			stored, err := os.ReadFile(filepath.Join(target.Dir, "R1-round-1.json"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := ParseVerdictV2(stored)
			if err != nil || got.ReviewedSHA != sha || len(got.ReviewedSHA) != 40 {
				t.Fatalf("short SHA was not stored as full SHA: %+v %v", got, err)
			}
		})
	}
}

func TestS135CommandDrop(t *testing.T) {
	target, data, resolve := authorisedSubmitFixture(t)
	v, _ := ParseVerdictV2(data)
	index := 7
	v.Verdict = "REQUEST_CHANGES"
	v.ConcreteChangesRequired = []ChangeRequired{{Text: "trace the branch", Basis: "traced", Command: &index}}
	var warnings []string
	target.Warn = func(warning string) { warnings = append(warnings, warning) }
	if _, err := Submit(target, mustMarshal(t, v), resolve); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(filepath.Join(target.Dir, "R1-round-1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte(`"command":`)) || len(warnings) != 1 || !strings.Contains(warnings[0], "/concrete_changes_required/0/command") {
		t.Fatalf("command was not dropped with its field path: %s %v", stored, warnings)
	}
	if _, err := ParseVerdictV2(stored); err != nil {
		t.Fatal(err)
	}
	v.ConcreteChangesRequired[0].Basis = "hypothesis"
	if _, err := ParseVerdictV2(mustMarshal(t, v)); err == nil {
		t.Fatal("hypothesis command must still be refused")
	}
}

func TestS135SubmitLockScope(t *testing.T) {
	target, data, resolve := authorisedSubmitFixture(t)
	seedTestRecords(t, target.Dir, submitLaunch(1, 1, "dispatched"))
	v, _ := ParseVerdictV2(data)
	v.Rationale = "see /tmp/source " + strings.Repeat("r", 10240)
	v.CommandsRun = []CommandRun{{Cmd: "cat /tmp/source", Exit: "0", Tail: "output"}}
	seen := map[string]int{}
	lockedReads, writes := 0, 0
	restore := SetDispositionLockHookForTest(func(event string, held bool) {
		seen[event]++
		if held && event != "store-read" && event != "store-write" && event != "token-check" {
			t.Errorf("%s ran under the disposition lock", event)
		}
		if event == "store-write" || event == "token-check" {
			if !held {
				t.Errorf("%s ran without the disposition lock", event)
			}
		}
		if event == "store-write" {
			writes++
		}
		if held && event == "store-read" {
			lockedReads++
		}
	})
	defer restore()
	if _, err := Submit(target, mustMarshal(t, v), resolve); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"parse", "model", "hygiene", "normalise", "token-check"} {
		if seen[event] == 0 {
			t.Errorf("missing %s event", event)
		}
	}
	if lockedReads < 2 || writes < 3 {
		t.Fatalf("missing locked reads or writes: %d %d", lockedReads, writes)
	}
	restore()
	t.Run("store recheck", func(t *testing.T) {
		target, data, baseResolver := authorisedSubmitFixture(t)
		before, err := os.ReadFile(filepath.Join(target.Dir, dispositionsFileName))
		if err != nil {
			t.Fatal(err)
		}
		changed, checked := false, false
		oldHook := submitLockHeldHook
		submitLockHeldHook = func() { changed = true }
		defer func() { submitLockHeldHook = oldHook }()
		resolve := func(p Panel, slot RosterSlot) (SubmitResolution, error) {
			effective, err := baseResolver(p, slot)
			effective.Recheck = func() error {
				checked = true
				if dispositionHeld.Load() == 0 {
					t.Error("store recheck ran without the disposition lock")
				}
				if changed {
					return fmt.Errorf("store state changed")
				}
				return nil
			}
			return effective, err
		}
		if _, err := Submit(target, data, resolve); err == nil || !strings.Contains(err.Error(), "store state changed") || !checked {
			t.Fatalf("submit did not re-read the external store state: %v", err)
		}
		after, err := os.ReadFile(filepath.Join(target.Dir, dispositionsFileName))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("changed store state wrote a ledger record: %v", err)
		}
		if _, err := os.Stat(filepath.Join(target.Dir, "R1-round-1.json")); !os.IsNotExist(err) {
			t.Fatal("changed store state wrote a verdict")
		}
	})
}

func TestS135NormaliseGrowth(t *testing.T) {
	for _, kind := range []string{"REQUEST_CHANGES", "REJECT", "hard_block"} {
		t.Run(kind, func(t *testing.T) {
			target, data, resolve := authorisedSubmitFixture(t)
			v, err := ParseVerdictV2(data)
			if err != nil {
				t.Fatal(err)
			}
			v.Verdict = kind
			if kind == "hard_block" {
				v.Verdict, v.HardBlock = "APPROVE", true
			}
			if kind == "REQUEST_CHANGES" {
				v.ConcreteChangesRequired = []ChangeRequired{{Text: strings.Repeat("/tmp/ ", 10000), Basis: "hypothesis"}}
			}
			v.Rationale = ""
			room := MaxVerdictBytes - len(mustMarshal(t, v)) - 1
			v.Rationale = strings.Repeat("/tmp/ ", room/6) + strings.Repeat("x", room%6)
			raw := mustMarshal(t, v)
			if len(raw) != MaxVerdictBytes-1 {
				t.Fatal("payload is not just below the incoming limit")
			}
			if _, err := ParseVerdictV2(raw); err != nil {
				t.Fatal(err)
			}
			receipt, err := Submit(target, raw, resolve)
			if err != nil {
				t.Fatalf("valid growing verdict was refused: %v", err)
			}
			stored, err := ReadVerdictFile(filepath.Join(target.Dir, "R1-round-1.json"), 2)
			if err != nil {
				t.Fatal(err)
			}
			if len(stored) <= MaxVerdictBytes || receipt.FileSHA256 != findingHash(stored) {
				t.Fatal("stored growth or receipt hash is wrong")
			}
			got, err := ParseStoredVerdictV2(stored)
			if err != nil {
				t.Fatalf("stored verdict does not parse: %v", err)
			}
			again, _, err := normaliseVerdict(stored, got, nil)
			if err != nil || !bytes.Equal(again, stored) {
				t.Fatalf("stored normalisation changed bytes: %v", err)
			}
			published, err := SubmitStored(target, stored, resolve)
			if err != nil || published.FileSHA256 != receipt.FileSHA256 {
				t.Fatalf("stored retry changed the receipt: %v", err)
			}
			if got.Rationale != RedactFindingPaths(v.Rationale) || len(got.ConcreteChangesRequired) != len(v.ConcreteChangesRequired) {
				t.Fatal("blocking text was shortened")
			}
			for i, item := range v.ConcreteChangesRequired {
				if got.ConcreteChangesRequired[i].Text != RedactFindingPaths(item.Text) {
					t.Fatal("blocking change text was shortened")
				}
			}
			result, err := TallyRecords(target.Dir, map[string][]byte{"R1-round-1.json": stored})
			if err != nil || len(result.Verdicts) != 1 || result.InvalidCount() != 0 {
				t.Fatalf("stored verdict did not tally: %v, %v", result, err)
			}
			if _, _, err := NormaliseVerdict(append(raw, ' ', ' '), nil); err == nil {
				t.Fatal("oversize incoming payload was accepted")
			}
		})
	}
}

func TestS135ArtifactPathUnchanged(t *testing.T) {
	target, data, resolve := authorisedSubmitFixture(t)
	v, err := ParseVerdictV2(data)
	if err != nil {
		t.Fatal(err)
	}
	v.Verdict = "REQUEST_CHANGES"
	v.Rationale = "inspect /tmp/source"
	v.ConcreteChangesRequired = []ChangeRequired{{Text: "fix /tmp/evidence", Basis: "traced", ArtifactPath: "internal/tmp/x.go"}}
	raw := mustMarshal(t, v)
	stored, _, err := NormaliseVerdict(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseStoredVerdictV2(stored)
	if err != nil {
		t.Fatal(err)
	}
	if got.ConcreteChangesRequired[0].ArtifactPath != v.ConcreteChangesRequired[0].ArtifactPath {
		t.Fatal("normalise changed the artifact path")
	}
	if got.Rationale != "inspect <path>" || got.ConcreteChangesRequired[0].Text != "fix <path>" {
		t.Fatal("prose was not redacted")
	}
	again, _, err := NormaliseVerdict(stored, nil)
	if err != nil || !bytes.Equal(again, stored) {
		t.Fatalf("normalisation is not idempotent: %v", err)
	}
	if _, err := Submit(target, raw, resolve); err != nil {
		t.Fatal(err)
	}
}
