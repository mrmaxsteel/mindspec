package panel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// briefHeaderOpen/briefHeaderClose delimit the managed region refreshed by
// default. An explicit BriefFile replaces the authored body
// below a refreshed managed header.
const (
	briefHeaderOpen  = "<!-- mindspec:panel-header -->"
	briefHeaderClose = "<!-- /mindspec:panel-header -->"
)

// briefStubBody is the skeleton written when no brief file is supplied on
// first creation. Fill it before dispatch; later default creates preserve it.
const briefStubBody = `## Summary

<!-- TODO(skill): one-paragraph summary of what this panel reviews -->

## Files in Scope

<!-- TODO(skill): the files/paths this review covers -->

## Acceptance Criteria

Use the quoted acceptance criteria in the managed region above.

## Prior-Round Asks

<!-- TODO(skill): concrete_changes_required from the previous round, if any -->

## Lens

<!-- TODO(skill): per-slot review lens assignments -->
`

// CreateInput contains caller-resolved registration values. The caller resolves
// the roster from config and the reviewed commit and digest from the target.
type CreateInput struct {
	// OrphanSlots fixes the slot decisions before the first tracker write.
	OrphanSlots       []string
	CreatedSlots      []string
	Lens              string
	Orchestrated      bool
	KernelGate        string
	Scope             []string
	BriefRegions      BriefRegions
	BriefFile         string
	BriefBody         string
	BeadID            *string
	Spec              string
	Target            string
	Round             int
	ExpectedReviewers int
	// ApproveThresholdExpr is retained for source compatibility, but never written.
	ApproveThresholdExpr string
	ReviewedHeadSHA      string
	SubjectDigest        string
	Gate                 string
	Roster               []RosterSlot
	// ReviewersOverride replaces the previous roster when --reviewers was supplied.
	ReviewersOverride bool
	// ReviewerOverrides applies slot=model or slot=family:model after roster selection.
	ReviewerOverrides []string
	// HasRunner validates a family carried from a round without family fields.
	HasRunner func(string) bool
	// ReportDropped receives each unbacked entry after the snapshot is written.
	ReportDropped func(string)
}

// CheckCreateRound refuses a round at or before the latest verdict round.
// Call it before scratch cleanup. Create also calls it before writing.
func CheckCreateRound(dir string, round int) error {
	res, err := Tally(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if res != nil && res.LatestRound > 0 && round <= res.LatestRound {
		return &CreateRoundConflict{Round: round, LatestRound: res.LatestRound}
	}
	return nil
}

// CheckCreate checks the input and existing panel files without writing.
// Call it before scratch cleanup. Create uses the same preparation step.
func CheckCreate(dir string, in CreateInput) error {
	_, err := prepareCreate(dir, in)
	return err
}

// CheckPublishedCreate checks an interrupted kernel registration without
// changing the panel. Only the same request, with no evidence in this round,
// can finish the store writes after Create has published its files.
func CheckPublishedCreate(dir string, in CreateInput) error {
	prepared, err := prepareCreate(dir, in)
	if err != nil {
		return err
	}
	reg := ReadRegistration(dir)
	if reg.Err != nil {
		return reg.Err
	}
	actual, err := json.Marshal(reg.Panel)
	if err != nil {
		return err
	}
	expected, err := json.Marshal(prepared.panel)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, expected) {
		return fmt.Errorf("published panel does not match the create request")
	}
	if !prepared.briefExists || string(prepared.existingBrief) != prepared.brief {
		return fmt.Errorf("published panel brief does not match the create request")
	}
	lines, err := ReadLedger(dir)
	if err != nil {
		return err
	}
	var wanted RoundRecord
	if err := json.Unmarshal(prepared.eventData, &wanted); err != nil {
		return err
	}
	found := false
	for _, line := range lines {
		var event RoundRecord
		if err := json.Unmarshal(line, &event); err != nil {
			return err
		}
		if event.Record != RecordRound {
			// Some events, such as abandon, do not carry a round number.
			if found || event.Round >= in.Round {
				return fmt.Errorf("published panel round has stored evidence")
			}
			continue
		}
		if event.Round < in.Round {
			continue
		}
		// Carried entries belong to the first publication, not this request.
		wanted.CreatedAt, wanted.Carried = event.CreatedAt, event.Carried
		expected, err := json.Marshal(wanted)
		if err != nil {
			return err
		}
		actual, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if found || !bytes.Equal(actual, expected) {
			return fmt.Errorf("published panel round does not match the create request")
		}
		found = true
	}
	if !found {
		return fmt.Errorf("published panel has no matching round record")
	}
	return nil
}

type preparedCreate struct {
	panel         Panel
	eventData     []byte
	existingBrief []byte
	briefExists   bool
	brief         string
	oldRound      int
	dropped       []string
}

// Create publishes whole files before the round record. Until the record is
// present, the same request can repeat publication. Tracker registration follows
// this call and remains the last write of the kernel create operation.
func Create(dir string, in CreateInput) error {
	prepared, err := prepareCreate(dir, in)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if prepared.briefExists && prepared.oldRound > 0 && in.Round > prepared.oldRound {
		archive := filepath.Join(dir, fmt.Sprintf("BRIEF-round-%d.md", prepared.oldRound))
		MarkDispositionEvent("create:archive")
		data, err := os.ReadFile(archive)
		if err == nil {
			if !bytes.Equal(data, prepared.existingBrief) {
				return fmt.Errorf("archive BRIEF differs from the previous brief")
			}
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("archive BRIEF: %w", err)
		} else if err := writePanelFile(archive, prepared.existingBrief, 0o644); err != nil {
			return err
		}
	}
	MarkDispositionEvent("create:snapshot")
	if err := WriteSnapshot(dir, prepared.panel); err != nil {
		return err
	}
	for _, name := range prepared.dropped {
		if in.ReportDropped != nil {
			in.ReportDropped("dropped unbacked " + termsafe.Escape(name))
		}
	}
	MarkDispositionEvent("create:brief")
	if err := writePanelFile(filepath.Join(dir, "BRIEF.md"), []byte(prepared.brief), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Join(dir, "BRIEF.md"), err)
	}
	MarkDispositionEvent("create:ledger")
	if err := withPanelDispositionLock(dir, func() error {
		return checkRecordsUsing(dir, true, appendWholeDispositionLine, prepared.eventData)
	}); err != nil {
		return err
	}
	return nil
}

// panelFileRenameHook injects a failure after temporary bytes are complete. Tests only.
var panelFileRenameHook func(string) error

// writePanelFile leaves a failed temporary file available for inspection. Only
// the rename publishes bytes, so a failed write never leaves a partial file.
func writePanelFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".panel-write-*")
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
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
	if panelFileRenameHook != nil {
		if err := panelFileRenameHook(path); err != nil {
			return err
		}
	}
	return os.Rename(f.Name(), path)
}

// appendWholeDispositionLine uses the same dedicated ledger lock as appends.
// Creation publishes the whole ledger so a short write cannot poison retries.
func appendWholeDispositionLine(path string, record []byte) error {
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	MarkDispositionEvent("store-write")
	data := append(bytes.TrimRight(existing, "\n"), '\n')
	if len(existing) == 0 {
		data = nil
	}
	data = append(data, bytes.TrimRight(record, "\n")...)
	data = append(data, '\n')
	return writePanelFile(path, data, dispositionsFileMode)
}

func prepareCreate(dir string, in CreateInput) (*preparedCreate, error) {
	if err := CheckLifecycleTarget(in.Gate, in.Spec, in.Target); err != nil {
		return nil, err
	}
	var suppliedBrief []byte
	if in.BriefFile != "" {
		var err error
		suppliedBrief, err = readBriefFile(in.BriefFile)
		if err != nil {
			return nil, err
		}
	}
	beadID := ""
	if in.BeadID != nil {
		beadID = *in.BeadID
	}
	binding, err := CreateBeadID(in.Gate, in.Target, beadID)
	if err != nil {
		return nil, err
	}
	in.BeadID = binding
	var old Panel
	var telemetryPresent bool
	if _, err := os.Stat(filepath.Join(dir, FileName)); err == nil {
		reg := load(dir)
		if reg.Err != nil {
			return nil, reg.Err
		}
		old = reg.Panel
		data, err := os.ReadFile(filepath.Join(dir, FileName))
		if err != nil {
			return nil, err
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			return nil, err
		}
		_, telemetryPresent = fields["telemetry"]
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read panel.json: %w", err)
	}
	if err := CheckCreateRound(dir, in.Round); err != nil {
		return nil, err
	}
	lines, err := ReadLedger(dir)
	if err != nil {
		return nil, err
	}
	var first, latest *RoundRecord
	backed := CarriedEntries{}
	var backedPlan []PlanDeferral
	abandonedAt := ""
	for _, line := range lines {
		var kind recordDiscriminator
		if err := json.Unmarshal(line, &kind); err != nil {
			return nil, err
		}
		switch kind.Record {
		case RecordRound:
			var r RoundRecord
			if err := json.Unmarshal(line, &r); err != nil {
				return nil, err
			}
			if first == nil {
				first = &r
				backed = r.Carried
			}
			latest = &r
			abandonedAt = ""
		case RecordRefutation:
			var r Refutation
			if err := json.Unmarshal(line, &r); err != nil {
				return nil, err
			}
			backed.Refutations = append(backed.Refutations, r)
		case RecordDeferral:
			var d Deferral
			if err := json.Unmarshal(line, &d); err != nil {
				return nil, err
			}
			backed.Deferrals = append(backed.Deferrals, d)
		case RecordDeferredToPlan:
			var d PlanDeferral
			if err := json.Unmarshal(line, &d); err != nil {
				return nil, err
			}
			backedPlan = append(backedPlan, d)
		case RecordRebind:
			var r Rebind
			if err := json.Unmarshal(line, &r); err != nil {
				return nil, err
			}
			backed.Rebinds = append(backed.Rebinds, r)
		case RecordAbandon:
			var a AbandonRecord
			if err := json.Unmarshal(line, &a); err != nil {
				return nil, err
			}
			abandonedAt = a.CreatedAt
		}
	}
	// A remaining marker still denotes a non-legacy registration. Create is the
	// recovery for hand edits, including removal of one of the markers.
	legacy := latest == nil && !telemetryPresent
	if legacy {
		checkEntry := func(entry interface{}, name string) error {
			data, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			if err := HygienePredicate(data); err != nil {
				return &CreateLegacyPathError{Entry: name}
			}
			return nil
		}
		for i, r := range old.Refutations {
			if err := checkEntry(r, fmt.Sprintf("refutation[%d] slot %s finding %s", i, r.Slot, r.Finding)); err != nil {
				return nil, err
			}
		}
		for i, d := range old.Deferrals {
			if err := checkEntry(d, fmt.Sprintf("deferral[%d] slot %s finding %s", i, d.Slot, d.Finding)); err != nil {
				return nil, err
			}
		}
		for i, r := range old.Rebinds {
			if err := checkEntry(r, fmt.Sprintf("rebind[%d] round %d from %s to %s", i, r.Round, r.FromSHA, r.ToSHA)); err != nil {
				return nil, err
			}
		}
	}
	carried := CarriedEntries{}
	var carriedPlan []PlanDeferral
	var dropped []string
	keep := func(ok bool, name string) bool {
		if legacy || ok {
			return true
		}
		dropped = append(dropped, name)
		return false
	}
	for i, r := range old.Refutations {
		if keep(matchesRefutation(r, backed.Refutations), fmt.Sprintf("refutations[%d] slot %s round %d finding %s", i, r.Slot, r.Round, r.Finding)) {
			carried.Refutations = append(carried.Refutations, r)
		}
	}
	for i, d := range old.Deferrals {
		if keep(matchesDeferral(d, backed.Deferrals), fmt.Sprintf("deferrals[%d] slot %s round %d finding %s bead %s", i, d.Slot, d.Round, d.Finding, d.Bead)) {
			carried.Deferrals = append(carried.Deferrals, d)
		}
	}
	for i, r := range old.Rebinds {
		if keep(matchesRebind(r, backed.Rebinds), fmt.Sprintf("rebinds[%d] round %d from %s to %s", i, r.Round, r.FromSHA, r.ToSHA)) {
			carried.Rebinds = append(carried.Rebinds, r)
		}
	}
	for i, d := range old.PlanDeferrals {
		if matchesPlanDeferral(d, backedPlan) {
			carriedPlan = append(carriedPlan, d)
		} else {
			dropped = append(dropped, fmt.Sprintf("plan_deferrals[%d]", i))
		}
	}
	roster := in.Roster
	countSource := "default"
	if in.ReviewersOverride {
		countSource = "explicit"
	}
	carrying := false
	if !in.ReviewersOverride {
		if latest != nil {
			roster = latest.Roster
			countSource = latest.ReviewerCountSource
			carrying = true
		} else if legacy && len(old.Roster) > 0 {
			roster = old.Roster
			countSource = old.ReviewerCountSource
			carrying = true
		}
	}
	if len(roster) < 2 {
		return nil, fmt.Errorf("a panel needs at least two reviewers; use --reviewers 2")
	}
	roster = append([]RosterSlot(nil), roster...)
	for i := range roster {
		if roster[i].Family == "" {
			if carrying {
				if in.HasRunner == nil || !in.HasRunner(roster[i].Model) {
					return nil, submitRefusal(fmt.Sprintf("cannot carry slot %s without a matching runner", roster[i].Slot), fmt.Sprintf("mindspec panel create %s --round %d --reviewers %d", promptShellQuote(filepath.Base(dir)), in.Round, len(in.Roster)))
				}
				roster[i].Family = roster[i].Model
			} else {
				roster[i].Family = "harness"
			}
		}
		if !modelSafe(roster[i].Model) {
			return nil, submitRefusal("invalid slot model", "set a non-empty model without whitespace, control bytes or a leading dash")
		}
	}
	if len(in.ReviewerOverrides) > 0 {
		if err := applyReviewerOverrides(roster, in.ReviewerOverrides, in.HasRunner); err != nil {
			return nil, err
		}
	}
	gate := in.Gate
	p := Panel{Orchestrated: in.Orchestrated, KernelGate: in.KernelGate, Scope: in.Scope, VerdictSchema: 2, BeadID: in.BeadID, Spec: in.Spec, Target: in.Target, Round: in.Round,
		ExpectedReviewers: len(roster), ReviewerCountSource: countSource, Roster: roster, ReviewedHeadSHA: in.ReviewedHeadSHA,
		SubjectDigest: in.SubjectDigest, Gate: gate, Telemetry: "required",
		Refutations: carried.Refutations, Deferrals: carried.Deferrals, PlanDeferrals: carriedPlan, Rebinds: carried.Rebinds,
		AbandonHistory: old.AbandonHistory}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if old.Abandoned {
		p.AbandonHistory = append(p.AbandonHistory, AbandonHistory{Reason: old.AbandonReason, AbandonedAt: abandonedAt, RevivedAt: now})
	}
	baseline := CarriedEntries{}
	if legacy {
		baseline = carried
	}
	spec := in.Spec
	if spec == "" {
		spec = "adhoc"
	}
	event := RoundRecord{OrphanSlots: in.OrphanSlots, CreatedSlots: in.CreatedSlots, Lens: in.Lens, Scope: in.Scope, VerdictSchema: 2, Record: RecordRound, Spec: spec, Panel: filepath.Base(dir), Round: p.Round,
		ReviewedHeadSHA: p.ReviewedHeadSHA, SubjectDigest: p.SubjectDigest, Target: p.Target,
		Gate: p.Gate, BeadID: p.BeadID, Roster: p.Roster, ExpectedReviewers: p.ExpectedReviewers,
		ReviewerCountSource: p.ReviewerCountSource, Telemetry: p.Telemetry, Carried: baseline, CreatedAt: now}
	eventData, err := json.Marshal(event)
	if err != nil {
		return nil, err
	}
	if err := Validate(eventData); err != nil {
		return nil, err
	}
	if err := HygienePredicate(eventData); err != nil {
		return nil, err
	}
	briefPath := filepath.Join(dir, "BRIEF.md")
	existing, readErr := os.ReadFile(briefPath)
	briefExists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return nil, fmt.Errorf("read %s: %w", briefPath, readErr)
	}
	prior := "none recorded"
	if in.BriefBody != "" && in.Round > 1 {
		prior = "See Prior-Round Asks in the generated body below."
	}
	if in.BriefBody == "" {
		priorData, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("consolidated-round-%d.md", in.Round-1)))
		if err == nil {
			prior = termsafe.Escape(string(priorData))
			// Quoted prose must not become region syntax or toggle fence scanning.
			trimmed := strings.TrimSpace(prior)
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") || markerLookalikeRE.MatchString(trimmed) ||
				trimmed == "<!-- mindspec:prior-round -->" || trimmed == "<!-- /mindspec:prior-round -->" {
				prior = "> " + prior
			}
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read prior round: %w", err)
		}
	}
	header := renderCreateBriefHeader(filepath.Base(dir), p, prior, in.BriefRegions)
	var newBrief string
	if in.BriefBody != "" {
		newBrief = header + "\n\n" + in.BriefBody
	} else if in.BriefFile != "" {
		newBrief = header + "\n\n" + string(suppliedBrief)
	} else if briefExists {
		newBrief, err = spliceBriefHeader(string(existing), header)
		if err != nil {
			return nil, fmt.Errorf("BRIEF.md header in %s: %w", briefPath, err)
		}
	} else {
		newBrief = header + "\n\n" + briefStubBody
	}
	// A snapshot of this round can precede its ledger record after a failed
	// publication. Keep the same request, even before the record exists.
	if in.Orchestrated && old.Round == in.Round {
		actual, err := json.Marshal(old)
		if err != nil {
			return nil, err
		}
		expected, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(actual, expected) {
			return nil, fmt.Errorf("published panel does not match the create request")
		}
		if briefExists && string(existing) != newBrief {
			var previous []byte
			if latest != nil && latest.Round < in.Round {
				previous, err = os.ReadFile(filepath.Join(dir, fmt.Sprintf("BRIEF-round-%d.md", latest.Round)))
				if err != nil && !os.IsNotExist(err) {
					return nil, err
				}
			}
			if previous == nil || !bytes.Equal(previous, existing) {
				return nil, fmt.Errorf("published panel brief does not match the create request")
			}
		}
	}

	return &preparedCreate{panel: p, eventData: eventData, existingBrief: existing, briefExists: briefExists, brief: newBrief, oldRound: old.Round, dropped: dropped}, nil
}

func renderCreateBriefHeader(slug string, p Panel, prior string, regions BriefRegions) string {
	header := renderBriefHeader(slug, p.Round, p.Target, p.ReviewedHeadSHA)
	header = renderBriefRegions(header, regions)
	var b strings.Builder
	b.WriteString("## Reviewer roster\n\n")
	for _, slot := range p.Roster {
		fmt.Fprintf(&b, "%s %s %s\n", slot.Slot, termsafe.Escape(slot.Model), termsafe.Escape(slot.Lens))
	}
	b.WriteString("\n<!-- mindspec:prior-round -->\n")
	b.WriteString(prior)
	b.WriteString("\n<!-- /mindspec:prior-round -->\n")
	return strings.TrimSuffix(header, briefHeaderClose) + b.String() + briefHeaderClose
}

// CreateLegacyPathError identifies a legacy entry that cannot enter the ledger.
// Callers render Recovery with their normal failure format.
type CreateLegacyPathError struct{ Entry string }

func (e *CreateLegacyPathError) Error() string {
	return "cannot carry legacy " + termsafe.Escape(e.Entry) + " with an absolute path"
}

func (e *CreateLegacyPathError) Recovery() string {
	return "remove the absolute path from " + termsafe.Escape(e.Entry) + " in the legacy panel.json, then run create again"
}

// CreateRoundConflict lets callers render a recovery using the resolved binding.
type CreateRoundConflict struct{ Round, LatestRound int }

func (e *CreateRoundConflict) Error() string {
	return fmt.Sprintf("cannot create round %d: verdict files already reach round %d", e.Round, e.LatestRound)
}

// CreateBeadID derives and validates the binding before callers resolve git or
// write files. An omitted gate is non-bead, like every gate other than bead.
func CreateBeadID(gate, target, beadID string) (*string, error) {
	if gate != "bead" {
		if beadID != "" {
			return nil, fmt.Errorf("--bead requires --gate bead")
		}
		return nil, nil
	}
	if !strings.HasPrefix(target, "bead/") {
		return nil, fmt.Errorf("--gate bead requires --target bead/<id>")
	}
	derived := strings.TrimPrefix(target, "bead/")
	if err := idvalidate.BeadID(derived); err != nil {
		return nil, fmt.Errorf("invalid bead target: %w", err)
	}
	if beadID != "" && beadID != derived {
		return nil, fmt.Errorf("--bead %q does not match --target %q", beadID, target)
	}
	return &derived, nil
}

// renderBriefHeader renders the machine-managed BRIEF region: the
// panel-identifying fields plus a fixed, non-panel-specific "Your job"
// verdict-output contract. This is the ONE place a reviewer's
// verdict-JSON instructions are written — the skill (Bead 5) no longer
// re-authors a second copy.
func renderBriefHeader(slug string, round int, target, sha string) string {
	var b strings.Builder
	b.WriteString(briefHeaderOpen)
	b.WriteString("\n## Panel Registration\n\n")
	fmt.Fprintf(&b, "- **Slug**: `%s`\n", slug)
	fmt.Fprintf(&b, "- **Round**: %d\n", round)
	fmt.Fprintf(&b, "- **Branch**: `%s`\n", target)
	fmt.Fprintf(&b, "- **Reviewed commit**: `%s`\n", sha)
	b.WriteString("\n## Your job\n\n")
	b.WriteString("Review the diff at the reviewed commit above and write your verdict as\n")
	fmt.Fprintf(&b, "a single JSON file named `<your-slot>-round-%d.json` beside this BRIEF\n", round)
	b.WriteString("(the panel artifact schema). Required and optional top-level fields:\n\n")
	b.WriteString("- `verdict` (required): one of `APPROVE`, `REQUEST_CHANGES`, `REJECT`.\n")
	b.WriteString("- `hard_block` (optional boolean, a top-level sibling of `verdict` — never\n")
	b.WriteString("  a per-finding field): set `true` only for an evidence-bearing halt that\n")
	b.WriteString("  no vote count may override.\n")
	b.WriteString("- `reviewer_id`, `confidence`, `rationale`, `concrete_changes_required`,\n")
	b.WriteString("  `findings`: reviewer-authored context, read presentation-only by\n")
	b.WriteString("  `mindspec panel tally` — not consumed by the gate decision.\n")
	b.WriteString(briefHeaderClose)
	return b.String()
}

// markerLookalikeRE loosely matches a line that RESEMBLES one of the
// two managed-region markers — the `<!--`/`-->` HTML-comment
// delimiters bracketing "mindspec:panel-header", optionally prefixed
// with "/" for the closing form — but tolerates internal whitespace
// drift (extra spaces, a tab) that keeps it from being an EXACT match
// of briefHeaderOpen/briefHeaderClose. It exists only to distinguish a
// mangled marker from genuinely marker-free legacy content (G1.2): a
// line that matches this pattern without exactly matching either
// marker constant is a corrupt marker, never legacy body text.
var markerLookalikeRE = regexp.MustCompile(`^<!--\s*/?\s*mindspec:panel-header\s*-->$`)

// scanNonFenceLines visits lines outside code fences in file order.
// A shorter fence cannot close a longer fence. The offset is in bytes.
func scanNonFenceLines(s string, fn func(offset int, content string)) {
	scanMarkdownLines(s, fn)
}

// findMarkerLines returns the byte offsets of every GENUINE occurrence
// of marker in s: a line, outside any fenced code block, whose content
// is EXACTLY marker and nothing else — no leading or trailing text on
// that line (G1.1). A marker string reproduced inside a fenced code
// block to document the header syntax, or quoted mid-line in prose or
// an inline code span, is not genuine and is never counted — this is
// what lets a BRIEF body quote the marker for documentation without
// jamming the next re-panel with a false duplicated-markers rejection.
func findMarkerLines(s, marker string) []int {
	var offsets []int
	scanNonFenceLines(s, func(offset int, content string) {
		if content == marker {
			offsets = append(offsets, offset)
		}
	})
	return offsets
}

// hasMarkerLookalike reports whether s contains a line, outside any
// fenced code block, that resembles a managed-region marker
// (markerLookalikeRE) without being an exact match — a marker mangled
// by stray whitespace (G1.2).
func hasMarkerLookalike(s string) bool {
	found := false
	scanNonFenceLines(s, func(_ int, content string) {
		if found {
			return
		}
		if markerLookalikeRE.MatchString(content) && content != briefHeaderOpen && content != briefHeaderClose {
			found = true
		}
	})
	return found
}

// spliceBriefHeader replaces the delimited machine-managed region in
// an existing BRIEF.md with header, preserving every other byte
// exactly. It returns an error — writing nothing — when the marker
// state is ambiguous or corrupt: more or fewer than one genuine
// opening/closing marker (findMarkerLines), a closing marker that
// precedes the opening one, or a marker mangled by stray whitespace
// where a naive scan would otherwise read the file as marker-free
// (hasMarkerLookalike, G1.2) — reject-as-corrupt rather than silently
// prepending a second header alongside the mangled one.
func spliceBriefHeader(existing, header string) (string, error) {
	opens := findMarkerLines(existing, briefHeaderOpen)
	closes := findMarkerLines(existing, briefHeaderClose)

	if len(opens) == 0 && len(closes) == 0 {
		if hasMarkerLookalike(existing) {
			return "", fmt.Errorf(
				"found a %s/%s marker mangled by stray whitespace, with no exact match — refusing to guess; fix or remove it by hand",
				briefHeaderOpen, briefHeaderClose)
		}
		// Legacy: no markers at all. Prepend a fresh region; the whole
		// existing file is kept byte-identical below it.
		return header + "\n\n" + existing, nil
	}
	if len(opens) != 1 || len(closes) != 1 {
		return "", fmt.Errorf(
			"expected exactly one genuine %q/%q marker pair (or neither), found %d opening and %d closing",
			briefHeaderOpen, briefHeaderClose, len(opens), len(closes))
	}

	openIdx := opens[0]
	closeIdx := closes[0]
	if closeIdx < openIdx {
		return "", fmt.Errorf(
			"closing marker %q precedes opening marker %q", briefHeaderClose, briefHeaderOpen)
	}
	closeEnd := closeIdx + len(briefHeaderClose)

	before := existing[:openIdx]
	after := existing[closeEnd:]
	return before + header + after, nil
}

// applyReviewerOverrides changes only existing slots, preserving their lenses.
func applyReviewerOverrides(roster []RosterSlot, overrides []string, hasRunner func(string) bool) error {
	seen := map[string]bool{}
	for _, override := range overrides {
		slot, value, ok := strings.Cut(override, "=")
		if !ok {
			return submitRefusal("invalid reviewer override", "use --reviewer R<n>=<model> or --reviewer R<n>=<family>:<model>")
		}
		if seen[slot] {
			return submitRefusal("duplicate reviewer override", "supply each reviewer slot once")
		}
		seen[slot] = true
		index := -1
		for i := range roster {
			if roster[i].Slot == slot {
				index = i
				break
			}
		}
		if index < 0 {
			return submitRefusal("reviewer slot is not on the roster", "select a slot from the panel roster")
		}
		family, model := roster[index].Family, value
		if f, m, qualified := strings.Cut(value, ":"); qualified {
			family, model = f, m
		}
		if hasRunner == nil || !hasRunner(family) {
			return submitRefusal("reviewer family has no runner", "select a family configured in panel.runners; a model id containing ':' must use R<n>=<family>:<model>")
		}
		if !modelSafe(model) {
			return submitRefusal("invalid reviewer model", "use a non-empty model without whitespace, control bytes or a leading dash")
		}
		roster[index].Family, roster[index].Model = family, model
	}
	return nil
}
