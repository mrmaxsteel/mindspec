package kernel

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/lifecycle"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/validate"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

const KeyADROverride = "mindspec_adr_override"
const KeyCompletionCheck = "mindspec_completion_check"

// CompletionCheck binds a result to the submitted commit and lease generation.
type CompletionCheck struct {
	Status     string `json:"status"`
	Commit     string `json:"commit"`
	Generation int    `json:"generation"`
	Output     string `json:"output,omitempty"`
	Fix        string `json:"fix,omitempty"`
}

// CompletionCheckRunner returns gate findings separately from tool failures.
type CompletionCheckRunner func(State, string, string) (string, error)

// CheckCompletion runs the same content gates as completion over committed work.
// Store inputs, including an override, come from the command's scoped snapshot.
func CheckCompletion(s State, item, commit string) (string, error) {
	phase.ObserveOperation("gate")
	phase.ObserveOperation("git")
	exec := executor.NewMindspecExecutor(s.Root)
	specBranch, err := workspace.SpecBranch(s.SpecID)
	if err != nil {
		return "", err
	}
	base, err := exec.MergeBase(specBranch, commit)
	if err != nil {
		return "", err
	}
	cfg, err := config.Load(s.configRoot())
	if err != nil {
		return "", err
	}
	wt, err := workspace.SpecWorktreePath(s.Root, cfg, s.SpecID)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(wt); os.IsNotExist(err) {
		wt = s.Root
	} else if err != nil {
		return "", err
	}
	owner := commit
	var conflicts []string
	if item == "" {
		base, err = briefBase(s, "", commit)
	} else {
		owner, conflicts, err = exec.LandingTree(wt, base, specBranch, commit)
	}
	if err != nil {
		return "", err
	}
	if len(conflicts) != 0 {
		for _, path := range conflicts {
			if filepath.Base(path) == "OWNERSHIP.yaml" {
				return "ownership manifest has a merge conflict: " + path, nil
			}
		}
	}
	docs := validate.ValidateDocsRange(s.Root, base, commit, owner, exec)
	adrs, _ := validate.CheckADRDivergence(s.Root, base, exec, s.SpecDir, item, commit, owner)
	override, _ := s.Records[item].Metadata[KeyADROverride].(string)
	var findings []string
	for _, r := range []*validate.Result{docs, adrs} {
		for _, issue := range r.Issues {
			if issue.Severity != validate.SevError {
				continue
			}
			// A failed read cannot prove that the submitted work is wrong.
			if issue.Name == "git-diff" || issue.Name == "adr-divergence-load" || issue.Name == "adr-divergence-diff" || issue.Name == "adr-divergence-attribute" {
				return "", fmt.Errorf("%s: %s", issue.Name, issue.Message)
			}
			if r == adrs && strings.TrimSpace(override) != "" {
				continue
			}
			findings = append(findings, issue.Name+": "+issue.Message)
		}
	}
	if item == "" {
		return strings.Join(findings, "\n"), nil
	}
	outcome, _, err := lifecycle.EvaluateWorkDestruction(s.Root, commit, specBranch)
	if err != nil {
		return "", err
	}
	switch outcome {
	case guard.DestructionAncestor, guard.DestructionClean:
	case guard.DestructionSuperseded, guard.DestructionStaleDeletion:
		findings = append(findings, "work-destruction: submitted content would replace landed work ("+outcome.String()+")")
	default:
		return "", fmt.Errorf("cannot verify work-destruction outcome: %s", outcome)
	}
	return strings.Join(findings, "\n"), nil
}

func needsCompletionCheck(s State, r Record) bool {
	t, has, _ := r.Tuple()
	receipt, ok, err := Decode[Receipt](r.Metadata, KeyClose)
	lease, leased, leaseErr := Decode[LeaseRecord](r.Metadata, KeyLease)
	if !leased || leaseErr != nil || lease.Generation <= 0 || (receipt.Generation != lease.Generation && receipt.SupersededGeneration != lease.Generation) {
		return false
	}
	return has && (t.Kind == "implement" || t.Kind == "fix") && r.Status == "closed" && ok && err == nil && receipt.Kind == "passed" && receipt.Commit != "" && ValidReceipt(s.Root, receipt, r.Metadata) == nil
}

func completionChecked(s State, r Record, allowPending bool) bool {
	if !needsCompletionCheck(s, r) {
		return true
	}
	// Only round authorization can proceed before the check action runs.
	result, ok, err := Decode[CompletionCheck](r.Metadata, KeyCompletionCheck)
	if !ok {
		return allowPending
	}
	receipt, _, _ := Decode[Receipt](r.Metadata, KeyClose)
	lease, _, _ := Decode[LeaseRecord](r.Metadata, KeyLease)
	return err == nil && result.Status == "PASS" && result.Commit == receipt.Commit && result.Generation == lease.Generation
}

// runCompletionChecks runs before reduction. All writes remain in the write plan.
func runCompletionChecks(s State) ([]Flag, map[string]CompletionCheck, error) {
	var flags []Flag
	checks := map[string]CompletionCheck{}
	if s.Halted() {
		return flags, checks, nil
	}
	for _, id := range s.Steps {
		r := s.Records[id]
		if !needsCompletionCheck(s, r) {
			continue
		}
		t, _, _ := r.Tuple()
		prior, ok, err := Decode[CompletionCheck](r.Metadata, KeyCompletionCheck)
		if err != nil {
			return flags, checks, err
		}
		receipt, _, _ := Decode[Receipt](r.Metadata, KeyClose)
		lease, _, err := Decode[LeaseRecord](r.Metadata, KeyLease)
		if err != nil {
			return flags, checks, err
		}
		// Keep bound results. A missing fix still needs its create write.
		fix, linked := completionFixFrom(s, id)
		bound := ok && (prior.Status == "PASS" || prior.Status == "FAIL") && prior.Commit == receipt.Commit && prior.Generation == lease.Generation
		if bound && (!linked || prior.Status == "FAIL" && prior.Fix == fix.Key()) && (prior.Fix == "" || owned(s, prior.Fix)) {
			continue
		}

		check := CompletionCheck{Status: "PASS", Commit: receipt.Commit, Generation: lease.Generation}
		runner := s.Store.CompletionChecker
		if runner == nil {
			runner = CheckCompletion
		}
		output, checkErr := runner(s, t.WorkItem, receipt.Commit)
		if checkErr != nil {
			check.Status, check.Output = "UNVERIFIED", termsafe.Escape(checkErr.Error())
			flags = append(flags, Flag{Code: "UNVERIFIED", Step: id, Message: check.Output, Repair: []string{"mindspec next-action --apply --spec " + s.SpecID}})
		} else if output != "" {
			check.Status, check.Output = "FAIL", termsafe.Escape(output)
		}
		checks[id] = check
		// Another apply on this store can finish while the runner is outside the lock.
		fresh, err := ReadState(s.Store, s.SpecID, s.SpecDir)
		if err != nil {
			return flags, checks, err
		}
		s = fresh
		latest, has, err := Decode[CompletionCheck](s.Records[id].Metadata, KeyCompletionCheck)
		if err != nil {
			return flags, checks, err
		}
		if has && latest != prior && (latest.Status == "PASS" || latest.Status == "FAIL") && latest.Commit == receipt.Commit && latest.Generation == lease.Generation {
			continue
		}
		fix, linked = completionFixFrom(s, id)
		if linked {
			check, _ = completionFixCheck(s, fix)
		} else if bound && prior.Status == "FAIL" && prior.Fix != "" {
			check, output = prior, prior.Output
		}
		checks[id] = check
		if check.Status == "FAIL" && !linked {
			gateBase := t.Gate
			if t.Kind == "implement" {
				gateBase = t.WorkItem + ".review"
			}
			gate := activeGate(s, gateBase)
			started, err := completionStartedRound(s, gate)
			if err != nil {
				return flags, checks, err
			}
			round := max(1, t.Round+1, started+1)
			for {
				check.Fix = fmt.Sprintf("%s.r%d.fix", gateBase, round)
				existing, exists := s.Records[check.Fix]
				from, _, _ := Decode[From](existing.Metadata, KeyFrom)
				if !exists || string(from) == id {
					break
				}
				round++
			}
			checks[id] = check
			writes := fixWrite(s, gate, round, receipt.Commit)
			for _, w := range writes {
				w.Create.Metadata[KeyReproduced] = []Finding{{Finding: "completion-check", FindingSHA256: recordDigest([]byte(output)), Text: check.Output}}
				w.Create.Metadata[KeyFrom] = From(id)
				if err := applyWrite(s.Store, w); err != nil {
					return flags, checks, err
				}
			}
		}
		if err := s.Store.WriteMetadata(id, Metadata(KeyCompletionCheck, check)); err != nil {
			return flags, checks, err
		}
	}
	return flags, checks, nil
}

// completionStartedRound counts registrations and existing reviewer slots.
func completionStartedRound(s State, gate string) (int, error) {
	reg, _, err := Decode[RegistrationRecord](s.Records[gate].Metadata, KeyRegistration)
	if err != nil {
		return 0, err
	}
	t, _, _ := s.Records[gate].Tuple()
	started := reg.Round
	for _, id := range s.Steps {
		st, _, _ := s.Records[id].Tuple()
		if st.Kind == "review-slot" && st.Gate == t.Gate {
			started = max(started, st.Round)
		}
	}
	return started, nil
}

func completionFixAtOrAfterRound(s State, gate string, round int) bool {
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		if t.Kind != "fix" || t.Gate != gate || t.Round < round || !passed(s, r) {
			continue
		}
		if _, ok := completionFixCheck(s, r); ok {
			return true
		}
	}
	return false
}

// completionFixCheck follows retry predecessors to the check that opened the fix.
func completionFixCheck(s State, r Record) (CompletionCheck, bool) {
	for owned(s, r.Key()) {
		from, ok, err := Decode[From](r.Metadata, KeyFrom)
		if err != nil || !ok {
			break
		}
		source := s.Records[string(from)]
		next, _ := nextAttempt(string(from))
		if next != r.Key() && needsCompletionCheck(s, source) {
			receipt, _, _ := Decode[Receipt](source.Metadata, KeyClose)
			lease, _, _ := Decode[LeaseRecord](source.Metadata, KeyLease)
			subject, _, _ := Decode[Subject](r.Metadata, KeySubject)
			if subject.Commit != receipt.Commit {
				return CompletionCheck{}, false
			}
			findings, _, _ := Decode[[]Finding](r.Metadata, KeyReproduced)
			var output []string
			for _, finding := range findings {
				output = append(output, finding.Text)
			}
			return CompletionCheck{Status: "FAIL", Commit: receipt.Commit, Generation: lease.Generation, Fix: r.Key(), Output: strings.Join(output, "\n")}, true
		}
		next, err = nextAttempt(string(from))
		if err != nil || next != r.Key() || source.Status != "closed" {
			break
		}
		r = source
	}
	return CompletionCheck{}, false
}

// completionFixFrom reads the authoritative link, not the source result's cache.
func completionFixFrom(s State, source string) (Record, bool) {
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		from, _, _ := Decode[From](r.Metadata, KeyFrom)
		if t.Kind == "fix" && string(from) == source {
			if check, ok := completionFixCheck(s, r); ok && check.Fix == id {
				return r, true
			}
		}
	}
	return Record{}, false
}

// VerificationText returns the approved work packet's verification section.
func VerificationText(description string) string {
	lines := strings.Split(description, "\n")
	var found bool
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "**Verification**" || strings.HasPrefix(trimmed, "### Verification") || trimmed == "## Verification" {
			found = true
			continue
		}
		if !found {
			continue
		}
		if strings.HasPrefix(trimmed, "**") || strings.HasPrefix(trimmed, "## ") || strings.HasPrefix(trimmed, "### ") {
			found = false
			continue
		}
		out = append(out, line)
	}
	text := strings.TrimSpace(strings.Join(out, "\n"))
	if text == "" {
		return "Run the verification commands in the approved plan."
	}
	return text
}
func renderVerification(b *strings.Builder, s State, item string) error {
	description := s.Records[item].Description
	if item == "" {
		data, err := os.ReadFile(filepath.Join(s.SpecDir, "plan.md"))
		if err != nil {
			return fmt.Errorf("cannot read plan verification commands: %w", err)
		}
		description = string(data)
	}
	b.WriteString("\nRun the plan verification commands, then make your commit:\n")
	b.WriteString(VerificationText(description))
	b.WriteByte('\n')
	return nil
}

// OverrideADR records a reason once. Identical retries do not write again.
func OverrideADR(s State, item, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return termsafe.NewFailure("an override needs a non-empty reason", "mindspec bead override-adr <bead-id> --reason <text>")
	}
	r, ok := s.Records[item]
	workItem := false
	for _, id := range s.Items {
		workItem = workItem || id == item
	}
	if !s.Enrolled {
		workItem = recordParent(r) == s.Epic && r.Type != "epic" && r.Type != "step" && r.Type != "decision"
	}
	if !ok || !workItem {
		return termsafe.NewFailure("select a work item in this spec", "mindspec state show --spec "+s.SpecID+"; select a work item and rerun the override command")
	}
	if prior, ok := r.Metadata[KeyADROverride].(string); ok && prior != "" {
		if prior == reason {
			return nil
		}
		return termsafe.NewFailure("this work item already has an override reason", "mindspec bead override-adr "+briefQuote(item)+" --reason "+briefQuote(prior))
	}
	return WithWritePlan(s, func(fresh State) error { return fresh.Store.WriteMetadata(item, Metadata(KeyADROverride, reason)) })
}

// recordUnverified marks only checks run by the apply whose commit failed.
// A store which rejects every write cannot retain the marker.
func recordUnverified(s State, checks map[string]CompletionCheck, cause error) error {
	if len(checks) == 0 {
		return nil
	}
	staged, err := s.Store.Stage()
	if err != nil {
		return err
	}
	for id, check := range checks {
		prior, ok, _ := Decode[CompletionCheck](s.Records[id].Metadata, KeyCompletionCheck)
		if ok && (prior.Status == "PASS" || prior.Status == "FAIL") && prior.Commit == check.Commit && prior.Generation == check.Generation {
			continue
		}
		check.Status, check.Output = "UNVERIFIED", termsafe.Escape(cause.Error())
		if err := staged.WriteMetadata(id, Metadata(KeyCompletionCheck, check)); err != nil {
			return err
		}
	}
	return staged.Commit()
}

// completionHoldsGate requires passed submissions and their bound check results.
// Initial authorization alone may proceed while a result is absent.
func completionHoldsGate(s State, item string, allowPending bool) bool {
	if r := s.ExcludedStep; r != nil {
		s.Records = maps.Clone(s.Records)
		s.Records[r.Key()] = *r
		s.Steps = append(append([]string{}, s.Steps...), r.Key())
	}
	var settled func(string, map[string]bool) bool
	settled = func(id string, seen map[string]bool) bool {
		if seen[id] {
			return false
		}
		seen[id] = true
		r := s.Records[id]
		if !passed(s, r) {
			// A retry replaces only a submission without a valid receipt.
			// A retry left behind a valid receipt does not hold the gate.
			if next, err := nextAttempt(id); err == nil && owned(s, next) {
				from, ok, err := Decode[From](s.Records[next].Metadata, KeyFrom)
				if err != nil || !ok || string(from) != id {
					return false
				}
				return settled(next, seen)
			}
			return false
		}
		if !needsCompletionCheck(s, r) {
			return true
		}
		if fix, ok := completionFixFrom(s, id); ok {
			return settled(fix.Key(), seen)
		}
		if completionChecked(s, r, allowPending) {
			return true
		}
		return false
	}
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		if t.WorkItem == item && needsCompletionCheck(s, r) && !settled(id, map[string]bool{}) {
			return true
		}
	}
	return false
}
