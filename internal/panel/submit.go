package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// SubmitTarget is resolved by the adapter. File binds a direct submission to
// its attempt directory; internal callers set Via and Attempt themselves.
type SubmitTarget struct {
	Dir         string
	Spec        string
	Panel       string
	Slot        string
	Round       int
	File        string
	SlotDir     string
	Via         string
	Attempt     int
	Reason      string
	Warn        func(string)
	AfterAppend func() error // crash-injection seam, after append and before rename
	Check       func() error // runs under the panel lock; must not acquire it again
}
type SubmitResolution struct {
	Family       string
	Model        string
	RunnerKind   string
	RunnerSource string
	Landed       bool
	ResolveSHA   func(string) (string, error)
	Recheck      func() error // Store re-reads only; Submit calls it under the lock.
}
type SubmitResolver func(Panel, RosterSlot) (SubmitResolution, error)

func submitRefusal(message, recovery string) error {
	return termsafe.NewFailure(message, recovery)
}
func modelSafe(model string) bool {
	if model == "" || strings.HasPrefix(model, "-") {
		return false
	}
	for _, r := range model {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func checkSubmitModel(model, expected string) error {
	MarkDispositionEvent("model")
	if !modelSafe(model) || model != expected {
		return verdictError("/model", "must be the slot's effective model and contain no whitespace, control byte or leading dash")
	}
	return nil
}

// Submit validates before the disposition lock. Under the lock it compares
// the exact source bytes, then writes the prepared records and verdict.
func Submit(target SubmitTarget, data []byte, resolve SubmitResolver) (SubmissionRecord, error) {
	return submit(target, data, resolve, false)
}

// SubmitStored checks and normalises a kernel record with the stored limit.
// It runs the same target and model checks as Submit.
func SubmitStored(target SubmitTarget, data []byte, resolve SubmitResolver) (SubmissionRecord, error) {
	return submit(target, data, resolve, true)
}

func submit(target SubmitTarget, data []byte, resolve SubmitResolver, isStored bool) (SubmissionRecord, error) {
	var selected SubmissionRecord
	hookCalled := false
	for retry := 0; retry < 16; retry++ {
		before, err := readSubmitFiles(target.Dir)
		if err != nil {
			return selected, err
		}
		var stored, submission, outcome []byte
		var recheck func() error
		stage := func(raw []byte, isOutcome bool) error {
			if err := Validate(raw); err != nil {
				return err
			}
			if err := HygienePredicate(raw); err != nil {
				return err
			}
			if isOutcome {
				outcome = raw
			} else {
				submission = raw
			}
			return nil
		}
		err = func() error {
			if !layoutComponent(target.Slot) {
				return submitRefusal("invalid slot name", "select a slot from the panel roster")
			}
			reg := load(target.Dir)
			if reg.Err != nil {
				return reg.Err
			}
			p := reg.Panel
			newRound := fmt.Sprintf("mindspec panel create %s --round %d", promptShellQuote(filepath.Base(target.Dir)), p.Round+1)
			if p.Abandoned {
				return submitRefusal("panel is abandoned", newRound)
			}
			if target.Panel != "" && target.Panel != filepath.Base(target.Dir) {
				return submitRefusal("panel target disagrees with its directory", "select the panel that owns the target directory")
			}
			if target.Spec != "" && target.Spec != p.Spec {
				return submitRefusal("spec differs from the panel", "select the panel's spec")
			}
			if target.Round != p.Round {
				return submitRefusal("round differs from the panel's current round", "select the panel's current round")
			}
			var roster *RosterSlot
			for i := range p.Roster {
				if p.Roster[i].Slot == target.Slot {
					roster = &p.Roster[i]
					break
				}
			}
			if roster == nil {
				return submitRefusal("slot is not on the roster", "select a slot from the panel roster")
			}
			lines, err := ReadLedger(target.Dir)
			if err != nil {
				return err
			}
			var round RoundRecord
			for _, line := range lines {
				var r RoundRecord
				if err := json.Unmarshal(line, &r); err != nil {
					return err
				}
				if r.Record == RecordRound {
					round = r
				}
			}
			if round.Round != target.Round || round.VerdictSchema != 2 {
				return submitRefusal("round does not accept submissions", newRound)
			}
			parse := ParseVerdictV2
			if isStored {
				parse = parseVerdictV2
			}
			v, err := parse(data)
			if err != nil {
				return err
			}
			if v.Slot != target.Slot {
				return verdictError("/slot", "differs from the target slot")
			}
			if v.Round != target.Round {
				return verdictError("/round", "differs from the target round")
			}
			if resolve == nil {
				return submitRefusal("runner resolver is required", "supply the panel runner resolver")
			}
			effective, err := resolve(p, *roster)
			if err != nil {
				return err
			}
			if effective.Landed {
				return submitRefusal("panel round has landed", newRound)
			}
			recheck = effective.Recheck
			if err := checkSubmitModel(v.Model, effective.Model); err != nil {
				return err
			}
			normalise := NormaliseVerdict
			if isStored {
				normalise = NormaliseStoredVerdict
			}
			prepared, warnings, err := normalise(data, effective.ResolveSHA)
			if err != nil {
				return err
			}
			for _, warning := range warnings {
				if target.Warn != nil {
					target.Warn(warning)
				} else {
					fmt.Fprintln(os.Stderr, "warning: "+warning)
				}
			}
			data := prepared
			v, err = ParseStoredVerdictV2(data)
			if err != nil {
				return err
			}
			stored = data
			via := target.Via
			if via == "" {
				via = "direct"
			}
			if via != "direct" && via != "launch" && via != "recover" {
				return submitRefusal("invalid submission source", "select direct, launch or recover as the submission source")
			}
			if via == "direct" && effective.RunnerKind == "process" {
				return submitRefusal("process slot requires mindspec panel launch", "mindspec panel launch")
			}
			latest, err := LatestSubmissions(target.Dir, target.Round)
			if err != nil {
				return err
			}
			previous := latest[target.Slot]
			hash := findingHash(data)
			same := previous.Seq > 0 && previous.FileSHA256 == hash
			if !same && v.ReviewedSHA != p.ReviewedHeadSHA {
				return verdictError("/reviewed_sha", "differs from the current reviewed head")
			}
			attempts, err := SlotAttempts(target.Dir, target.Round)
			if err != nil {
				return err
			}
			events := attempts[target.Slot]
			k := 0
			var start LaunchRecord
			outcomes := map[int]LaunchRecord{}
			for _, e := range events {
				if e.Status == "started" || e.Status == "dispatched" {
					if e.Attempt >= k {
						k = e.Attempt
						start = e.LaunchRecord
					}
				} else {
					outcomes[e.Attempt] = e.LaunchRecord
				}
			}
			attempt := target.Attempt
			replaceAttempt := fmt.Sprintf("mindspec panel checkout --slot %s --dispatch --replace", promptShellQuote(target.Slot))
			if via == "direct" {
				attempt = 0
				j, err := AttemptFromPath(target.SlotDir, target.File)
				if err != nil {
					return err
				}
				if j > 0 {
					if j < k {
						return submitRefusal(fmt.Sprintf("attempt %d was superseded by %d", j, k), "submit the verdict from the latest dispatched attempt")
					}
					if j > k || k == 0 {
						return submitRefusal(fmt.Sprintf("attempt %d was not dispatched", j), replaceAttempt)
					}
					if outcome, ok := outcomes[j]; ok && outcome.Status != "submitted" {
						return submitRefusal(fmt.Sprintf("attempt %d ended with %s", j, outcome.Status), replaceAttempt)
					}
				}
				if start.Status == "dispatched" {
					attempt = k
				}
			}
			now := time.Now().UTC().Format(time.RFC3339)
			if same {
				selected = previous
			} else {
				selected = SubmissionRecord{Record: RecordVerdict, Spec: RecordSpec(p), Panel: filepath.Base(target.Dir), Slot: target.Slot, Round: target.Round, Seq: previous.Seq + 1, Status: v.Status, Verdict: v.Verdict, Family: effective.Family, Model: effective.Model, RunnerKind: effective.RunnerKind, RunnerSource: effective.RunnerSource, Via: via, Attempt: attempt, Reason: target.Reason, FileSHA256: hash, CreatedAt: now, HardBlock: v.HardBlock}
				raw, err := json.Marshal(selected)
				if err != nil {
					return err
				}
				if err := stage(raw, false); err != nil {
					return err
				}
			}
			if via == "direct" && start.Status == "dispatched" {
				if _, ended := outcomes[k]; !ended {
					outcome := start
					outcome.Status = "submitted"
					outcome.Seq = selected.Seq
					outcome.CreatedAt = now
					raw, _ := json.Marshal(outcome)
					return stage(raw, true)
				}
			}
			return nil
		}()
		if err != nil {
			return selected, err
		}
		stale := false
		err = withPanelDispositionLock(target.Dir, func() error {
			if !hookCalled && submitLockHeldHook != nil {
				hookCalled = true
				submitLockHeldHook()
			}
			after, err := readSubmitFiles(target.Dir)
			if err != nil {
				return err
			}
			for name, old := range before {
				if !bytes.Equal(old, after[name]) {
					stale = true
					return nil
				}
			}
			if target.Check != nil {
				if err := target.Check(); err != nil {
					return err
				}
			}
			if recheck != nil {
				MarkDispositionEvent("store-read")
				if err := recheck(); err != nil {
					return err
				}
			}
			if len(submission) > 0 {
				if err := appendDispositionLine(filepath.Join(target.Dir, dispositionsFileName), submission); err != nil {
					return err
				}
			}
			if target.AfterAppend != nil {
				if err := target.AfterAppend(); err != nil {
					return err
				}
			}
			if err := writeVerdictBytes(target.Dir, target.Slot, target.Round, stored); err != nil {
				return err
			}
			if len(outcome) > 0 {
				return appendDispositionLine(filepath.Join(target.Dir, dispositionsFileName), outcome)
			}
			return nil
		})
		if err != nil || !stale {
			return selected, err
		}
	}
	return selected, submitRefusal("panel changed during submission", "submit the same verdict again")
}

func readSubmitFiles(dir string) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, name := range []string{FileName, dispositionsFileName} {
		MarkDispositionEvent("store-read")
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil && !(name == dispositionsFileName && os.IsNotExist(err)) {
			return nil, err
		}
		out[name] = data
	}
	return out, nil
}

func writeVerdictBytes(dir, slot string, round int, data []byte) error {
	MarkDispositionEvent("store-write")
	// A slot comes from the roster but is still repo-authored input.
	if !layoutComponent(slot) {
		return submitRefusal("invalid slot name", "select a slot from the panel roster")
	}
	f, err := os.CreateTemp(dir, ".verdict-*.json")
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, fmt.Sprintf("%s-round-%d.json", slot, round)))
}
