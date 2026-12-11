package panel

import (
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// PassRule is the single vote rule. Freshness is supplied by the caller;
// approval counts are not decision inputs. Effective deferrals discharge findings.
func (r *Result) PassRule(fresh bool) bool {
	return fresh && r.intactError() == nil && !r.RoundMismatch && r.Complete() &&
		r.Rejects == 0 && len(r.HardBlocks) == 0 && r.InvalidCount() == 0 &&
		!r.unexpectedVeto() && len(r.UnresolvedVerdicts()) == 0
}

func (r *Result) intactError() error {
	if r.PanelErr != nil || r.Panel == nil {
		return fmt.Errorf("panel registration unreadable")
	}
	p := r.Panel
	scope := " --spec " + promptShellQuote(p.Spec)
	if p.Gate == "adhoc" {
		scope = " --gate adhoc"
	}
	recovery := fmt.Sprintf("mindspec panel create %s%s --round %d", promptShellQuote((&Registration{Dir: r.Dir}).Slug()), scope, p.Round+1)
	if p.ExpectedReviewers < 2 {
		return termsafe.NewFailure("panel registration requires at least 2 reviewers", recovery+" --reviewers 2")
	}
	if r.IntegrityErr != nil {
		return termsafe.NewFailure(fmt.Sprintf("panel.json changed outside the panel verbs (%s)", r.IntegrityErr.Error()), recovery)
	}
	return nil
}

// Intact reports registration failures that prevent any tally outcome.
func (r *Result) Intact() error { return r.intactError() }

func invalidVerdict(v Verdict) bool {
	return v.Invalid || (v.Verdict != VerdictApprove && v.Verdict != VerdictReject && v.Verdict != VerdictRequestChanges)
}

func (r *Result) InvalidCount() int {
	n := 0
	for _, v := range r.Verdicts {
		if invalidVerdict(v) {
			n++
		}
	}
	for _, v := range r.Unexpected {
		if invalidVerdict(v) {
			n++
		}
	}
	return n
}

func (r *Result) vetoSummary() string {
	rejectOrHard := r.Rejects > 0 || len(r.HardBlocks) > 0
	for _, v := range r.Unexpected {
		rejectOrHard = rejectOrHard || v.Verdict == VerdictReject || v.HardBlock
	}
	if rejectOrHard {
		if r.InvalidCount() > 0 {
			return "HARD block / REJECT / INVALID"
		}
		return "HARD block / REJECT"
	}
	return "INVALID"
}

func (r *Result) unexpectedVeto() bool {
	for _, v := range r.Unexpected {
		if v.Verdict == VerdictReject || v.HardBlock || invalidVerdict(v) {
			return true
		}
	}
	return false
}

func (r *Result) unexpectedVetoNames() string {
	var names []string
	for _, v := range r.Unexpected {
		if v.Verdict == VerdictReject || v.HardBlock || invalidVerdict(v) {
			names = append(names, termsafe.Escape(v.File))
		}
	}
	if len(names) == 0 {
		return ""
	}
	return ", unexpected veto: " + strings.Join(names, ", ")
}

func (r *Result) refutationApplies(v Verdict, ref Refutation) bool {
	if r.Panel == nil || v.HardBlock || invalidVerdict(v) || v.Verdict != VerdictRequestChanges || ref.Slot != v.Slot || ref.Round != r.LatestRound {
		return false
	}
	if ref.FindingSHA256 == "" {
		return r.Panel.Telemetry == ""
	}
	if !validFindingID(ref.Finding) {
		return false
	}
	if v.payload != nil {
		identity, err := FindingIdentity(*v.payload, ref.Finding)
		return err == nil && ref.FindingSHA256 == identity
	}
	// Legacy in-memory verdicts can carry only cached hashes.
	if ref.Finding == "slot" {
		return ref.FindingSHA256 == v.SlotSHA256
	}
	for _, f := range v.Findings {
		if ref.Finding == f.ID && ref.FindingSHA256 == f.SHA256 {
			return true
		}
	}
	return false
}

// RefutationCoversFinding checks the current verdict and the stored finding identity.
// A slot refutation covers each unchanged item in that slot and round.
func (r *Result) RefutationCoversFinding(ref Refutation, slot string, round int, finding Finding) bool {
	if ref.Slot != slot || ref.Round != round {
		return false
	}
	for _, v := range r.Verdicts {
		if v.Slot != slot || !r.refutationApplies(v, ref) {
			continue
		}
		for _, current := range v.Findings {
			if current.ID == finding.ID && current.SHA256 == finding.SHA256 &&
				(ref.Finding == "slot" || ref.FindingSHA256 == "" || ref.Finding == finding.ID) {
				return true
			}
		}
	}
	return false
}

func (r *Result) unresolvedFindings(v Verdict) []string {
	if r.Panel == nil {
		return []string{"slot"}
	}
	// Legacy in-memory fixtures can omit finding payloads; their unpinned
	// refutations retain the legacy slot semantics.
	for _, ref := range r.Panel.Refutations {
		if r.refutationApplies(v, ref) && (ref.Finding == "slot" || ref.FindingSHA256 == "") {
			return nil
		}
	}
	var unresolved []string
	deferrals := r.EffectiveDeferrals()
	planDeferrals := r.EffectivePlanDeferrals()
	for _, f := range v.Findings {
		covered := false
		for _, ref := range r.Panel.Refutations {
			if ref.Finding == f.ID && r.refutationApplies(v, ref) {
				covered = true
				break
			}
		}
		for _, d := range deferrals {
			if d.Slot == v.Slot && (d.Finding == "slot" || d.Finding == f.ID) {
				covered = true
			}
		}
		for _, d := range planDeferrals {
			if d.Slot == v.Slot && d.Finding == f.ID {
				covered = true
			}
		}
		if !covered {
			unresolved = append(unresolved, f.ID)
		}
	}
	if len(v.Findings) == 0 {
		return []string{"slot"}
	}
	return unresolved
}

// UnresolvedNames names each unresolved finding, including text-hash mismatches.
func (r *Result) UnresolvedNames() string {
	var names []string
	for _, v := range r.UnresolvedVerdicts() {
		label := termsafe.Escape(v.Slot)
		if r.Panel != nil && v.Verdict == VerdictRequestChanges {
			label += " (" + strings.Join(r.unresolvedFindings(v), ", ") + ")"
		}
		names = append(names, label)
	}
	return strings.Join(names, ", ")
}

func (r *Result) ResolvedCount() int {
	n := 0
	for _, v := range r.Verdicts {
		if v.Verdict == VerdictRequestChanges && r.isRefuted(v.Slot) {
			n++
		}
	}
	return n
}

func (r *Result) invalidNames() string {
	var names []string
	for _, v := range r.Verdicts {
		if invalidVerdict(v) {
			names = append(names, termsafe.Escape(v.Slot))
		}
	}
	if len(names) == 0 {
		return ""
	}
	return ", INVALID from " + strings.Join(names, ", ")
}

// EffectiveDeferrals returns current, text-pinned deferrals. A covering
// refutation supersedes a deferral, including part of a slot-level deferral.
// Slot-level records retain their identity for audit and recovery. Text lists
// are derived from the live verdict, so superseded items need no bd check.
func (r *Result) EffectiveDeferrals() []Deferral {
	if r.Panel == nil {
		return nil
	}
	var out []Deferral
	for _, d := range r.Panel.Deferrals {
		if validateDeferral(d) != nil {
			continue
		}
		for _, v := range r.Verdicts {
			if !r.deferralSourceApplies(d, v) || !r.refutationApplies(v, Refutation{Slot: d.Slot, Round: d.Round, Finding: d.Finding, FindingSHA256: d.FindingSHA256}) {
				continue
			}
			if len(r.DeferralTexts(d)) > 0 {
				out = append(out, d)
			}
		}
	}
	return out
}

// deferralSourceApplies excludes audit-only APPROVE deferrals and replaced
// submissions. Unbound legacy entries apply only to current REQUEST_CHANGES.
func (r *Result) deferralSourceApplies(d Deferral, v Verdict) bool {
	if r.Panel == nil || d.Slot != v.Slot || d.Round != r.LatestRound || v.Verdict != VerdictRequestChanges || v.HardBlock || invalidVerdict(v) {
		return false
	}
	if d.SourceVerdict == "" && d.SourceFileSHA256 == "" {
		return true
	}
	return d.SourceVerdict == VerdictRequestChanges && d.SourceFileSHA256 != "" && d.SourceFileSHA256 == v.FileSHA256
}

// DeferralTexts returns current REQUEST_CHANGES findings whose source submission
// still matches, excluding findings superseded by a refutation.
func (r *Result) DeferralTexts(d Deferral) []string {
	var texts []string
	for _, v := range r.Verdicts {
		if !r.deferralSourceApplies(d, v) {
			continue
		}
		for _, f := range v.Findings {
			if d.Finding != "slot" && d.Finding != f.ID {
				continue
			}
			covered := false
			for _, ref := range r.Panel.Refutations {
				if r.RefutationCoversFinding(ref, v.Slot, r.LatestRound, f) {
					covered = true
				}
			}
			if !covered {
				texts = append(texts, f.Text)
			}
		}
	}
	return texts
}

func validateDeferral(d Deferral) error {
	if d.SourceVerdict != "" || d.SourceFileSHA256 != "" {
		sourceHash, err := hex.DecodeString(d.SourceFileSHA256)
		if err != nil || len(sourceHash) != 32 || (d.SourceVerdict != VerdictApprove && d.SourceVerdict != VerdictRequestChanges) {
			return fmt.Errorf("invalid deferral source")
		}
	}
	hash, err := hex.DecodeString(d.FindingSHA256)
	if err != nil || len(hash) != 32 || !validFindingID(d.Finding) || d.Slot == "" || d.Round < 1 || strings.TrimSpace(d.By) == "" || strings.TrimSpace(d.FindingText) == "" {
		return fmt.Errorf("invalid deferral fields")
	}
	if _, err := time.Parse(time.RFC3339Nano, d.CreatedAt); err != nil {
		return err
	}
	return idvalidate.BeadID(d.Bead)
}
