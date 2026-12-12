package panel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// Canonical verdict strings as written by panel reviewers
// (plugins/mindspec/skills/ms-panel-run verdict-JSON contract).
// Comparison is whitespace-trimmed and case-insensitive; the
// canonical uppercase forms are what Result stores.
const (
	VerdictApprove        = "APPROVE"
	VerdictRequestChanges = "REQUEST_CHANGES"
	VerdictReject         = "REJECT"
)

// verdictFileRE matches reviewer verdict files: <slot>-round-<N>.json
// where N >= 1 (rounds are 1-based; a `-round-0.json` file is a
// nonconforming writer and must NOT match — if it did, LatestRound
// would be 0, which reads as "no verdict files", and a directory of
// round-0 APPROVEs would present as a clean, mismatch-free state in
// the gate-passing direction). The consolidated change list
// (consolidated-round-<N>.md) does not match (different extension);
// arbitrary other JSON files without the -round-<N> suffix are
// ignored.
var verdictFileRE = regexp.MustCompile(`^(.+)-round-([1-9][0-9]*)\.json$`)

// RoundVerdictFiles lists the files that belong to a round, including files
// outside the roster. It uses the same filename grammar as the tally.
func RoundVerdictFiles(dir string, round int) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := verdictFileRE.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		n, err := strconv.Atoi(match[2])
		if err == nil && n == round {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// RoundVerdictBytes returns the verdict bytes of round, keyed by verdict
// file name. A stored record gives the bytes of its name, also when a file of
// that name is on disk. A file with no record gives its own bytes. A name
// that maps to nil gives nothing, and its file is not read. So the
// record-backed names read the same in every checkout. A nil records map
// gives the disk files only.
func RoundVerdictBytes(dir string, round int, records map[string][]byte) (map[string][]byte, error) {
	lines, err := ReadLedger(dir)
	if err != nil {
		return nil, err
	}
	schema := 0
	for _, line := range lines {
		var event RoundRecord
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, err
		}
		if event.Record == RecordRound && event.Round == round {
			schema = event.VerdictSchema
		}
	}
	names, err := RoundVerdictFiles(dir, round)
	if err != nil {
		return nil, err
	}
	out := map[string][]byte{}
	for name, data := range records {
		if data == nil {
			// A withheld record gives no bytes, and its file is not read.
			continue
		}
		match := verdictFileRE.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		if n, err := strconv.Atoi(match[2]); err == nil && n == round {
			if schema == 2 && len(data) > MaxStoredVerdictBytes {
				return nil, &VerdictReadError{Name: name, Err: fmt.Errorf("stored verdict exceeds %d bytes", MaxStoredVerdictBytes)}
			}
			out[name] = data
		}
	}
	for _, name := range names {
		if _, ok := records[name]; ok {
			continue
		}
		data, err := ReadVerdictFile(filepath.Join(dir, name), schema)
		if err != nil {
			return nil, &VerdictReadError{Name: name, Err: err}
		}
		out[name] = data
	}
	return out, nil
}

// VerdictReadError reports a listed verdict file that cannot be read.
type VerdictReadError struct {
	Name string
	Err  error
}

func (e *VerdictReadError) Error() string { return e.Err.Error() }
func (e *VerdictReadError) Unwrap() error { return e.Err }

// ConsolidatedName returns the basename of the consolidated
// concrete_changes_required list for a round, as written by
// /ms-panel-tally: consolidated-round-<N>.md.
func ConsolidatedName(round int) string {
	return fmt.Sprintf("consolidated-round-%d.md", round)
}

// Verdict is one reviewer's parsed verdict or read failure from the latest round.
type Verdict struct {
	// Model is the effective model recorded by the accepted submission.
	Model string
	// File is the basename, e.g. "codex-correctness-round-2.json".
	File string
	// Slot is the reviewer slot derived from the filename
	// (everything before "-round-<N>.json").
	Slot string
	// Round is the filename-derived round number.
	Round int
	// Verdict is the canonicalized verdict string (VerdictApprove,
	// VerdictRequestChanges, VerdictReject, or the trimmed-uppercased
	// raw value if the reviewer wrote something else).
	Verdict string
	// HardBlock reports the optional `"hard_block": true` flag —
	// evidence-bearing gates (missing measurement artifacts etc.)
	// that no vote count may override.
	HardBlock  bool
	Invalid    bool
	Findings   []Finding
	FileSHA256 string
	SlotSHA256 string
	payload    *FindingVerdict
	// ArtifactPaths maps v2 finding IDs to their optional repository paths.
	ArtifactPaths map[string]string
	// ReadError marks an unreadable verdict as INVALID. It cannot supply findings.
	ReadError string
}

// verdictJSON validates the core verdict fields before finding payload parsing.
type verdictJSON struct {
	Verdict   string `json:"verdict"`
	HardBlock bool   `json:"hard_block"`
}

// Result is the tally of one panel directory: the parsed registration
// plus the verdict state of the latest round. It is a pure
// fs-derived report — the staleness inputs it carries
// (Panel.ReviewedHeadSHA, Panel.Target, Panel.BeadID) are for the
// CALLER to check against live git state; Result itself renders no
// pass/block decision (the decision matrix is the pre-complete
// hook's, Spec 093 Req 12).
type Result struct {
	// Dir is the absolute panel directory.
	Dir string

	// Panel is the parsed panel.json; nil when the directory carries
	// no panel.json (unregistered — fail-open territory, HC-4).
	Panel *Panel
	// PanelErr records a panel.json read/parse failure (the file
	// exists but is unusable). A registered-but-malformed panel must
	// not be treated as "no panel" by gating consumers.
	PanelErr error
	// RecordsErr records that the stored slot verdicts of an enrolled
	// panel cannot be read. PanelErr is also set, so every reader fails
	// closed; the gate decision names this cause, not panel.json.
	RecordsErr    error
	IntegrityErr  error
	Unexpected    []Verdict
	Unsubmitted   []string
	NotIn         []ExcludedVerdict
	VerdictSchema int
	// RoundReviewedHeadSHA comes from the round event, never a rebind.
	RoundReviewedHeadSHA string

	// LatestRound is the FILENAME-derived latest round: max(N) over
	// `*-round-<N>.json` in the directory. 0 when no verdict files
	// exist. This is authoritative over Panel.Round, which can lag
	// (the writer bumps it in /ms-panel-run step 0; reviewers write
	// files independently).
	LatestRound int
	// RoundMismatch reports Panel.Round != LatestRound, in EITHER
	// direction, whenever both a registration and at least one
	// verdict file exist. Lagging panel.json (files ahead) means
	// step 0 wasn't re-run; a leading panel.json (round bumped, no
	// new files yet) means a re-panel is in flight — in both cases
	// the tally below reflects LatestRound and must not be read as
	// the registered round's outcome.
	RoundMismatch bool

	// Verdicts are parsed verdicts and INVALID read failures of LatestRound,
	// sorted by Slot. Verdict files from earlier rounds are never tallied.
	Verdicts []Verdict
	// Approves and Rejects count canonical APPROVE / REJECT verdicts
	// in Verdicts. REQUEST_CHANGES (and anything unrecognized) is
	// neither.
	Approves int
	Rejects  int
	// HardBlocks lists the slots whose verdict set hard_block: true.
	HardBlocks []string

	// Malformed lists the basenames of LatestRound verdict files
	// that could not be parsed, plus pre-v2 read failures. They appear here by
	// name and contribute nothing to Verdicts or the counts. An
	// unparseable roster verdict counts as MISSING.
	Malformed []string

	// HasConsolidated reports whether consolidated-round-<LatestRound>.md
	// exists (the /ms-bead-fix input for this round).
	HasConsolidated bool
}

// ExcludedVerdict identifies a parsed roster file that cannot count.
type ExcludedVerdict struct{ File, Reason string }

// ExclusionLines names each present verdict that the tally does not count,
// with its cause, as "<file> not counted: <reason>". Each part is escaped.
func (r *Result) ExclusionLines() []string {
	var out []string
	for _, v := range r.NotIn {
		out = append(out, termsafe.Escape(v.File)+" not counted: "+termsafe.Escape(v.Reason))
	}
	return out
}

// ExpectedReviewers returns the registered reviewer count, 0 when
// unregistered/malformed.
func (r *Result) ExpectedReviewers() int {
	if r.Panel == nil {
		return 0
	}
	return r.Panel.ExpectedReviewers
}

// MissingCount is the number of expected reviewers without a valid
// verdict in the latest round (malformed ones included — they are
// named in Malformed). Never negative.
func (r *Result) MissingCount() int {
	n := r.ExpectedReviewers() - len(r.Verdicts)
	if n < 0 {
		return 0
	}
	return n
}

// Complete reports whether every expected reviewer has a valid
// verdict in the latest round. False for unregistered or malformed
// registrations (ExpectedReviewers 0 is never "complete").
func (r *Result) Complete() bool {
	if r.ExpectedReviewers() <= 0 || len(r.Verdicts) < r.ExpectedReviewers() {
		return false
	}
	if r.Panel != nil {
		for _, slot := range r.Panel.Roster {
			present := false
			for _, verdict := range r.Verdicts {
				if verdict.Slot == slot.Slot {
					present = true
					break
				}
			}
			if !present {
				return false
			}
		}
	}
	return true
}

// UnresolvedVerdicts returns the latest-round verdicts whose canonical
// Verdict is neither VerdictApprove nor VerdictReject — i.e. REQUEST_CHANGES
// plus anything unrecognized, exactly the "neither" set the Approves/Rejects
// doc comment above names. REJECTs are deliberately excluded: they are leg
// (9)'s business (PanelGateDecision) and must never be treated as merely
// "unresolved" even if leg ordering were ever edited. Verdicts is already
// slot-sorted (see Tally), so the returned slice — and every message built
// from it — is deterministic (Spec 114 R1).
//
// Only REQUEST_CHANGES findings can be discharged. Matching uses the latest
// round and current finding hashes; vetoes remain independently blocking.
func (r *Result) UnresolvedVerdicts() []Verdict {
	var out []Verdict
	for _, v := range r.Verdicts {
		if v.Verdict == VerdictApprove || v.Verdict == VerdictReject {
			continue
		}
		if v.Verdict == VerdictRequestChanges && r.isRefuted(v.Slot) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// isRefuted requires every current finding to have an applicable refutation.
func (r *Result) isRefuted(slot string) bool {
	for _, v := range r.Verdicts {
		if v.Slot == slot {
			return len(r.unresolvedFindings(v)) == 0 && v.Verdict == VerdictRequestChanges && !v.HardBlock && !v.Invalid
		}
	}
	return false
}

// AppliedRefutations reports each effective entry, deduplicated by slot,
// round, finding and hash. A partially resolved slot still has effective entries.
func (r *Result) AppliedRefutations() []Refutation {
	if r.Panel == nil {
		return nil
	}
	var out []Refutation
	seen := map[string]bool{}
	for _, v := range r.Verdicts {
		if v.Verdict != VerdictRequestChanges || v.HardBlock || v.Invalid {
			continue
		}
		for _, ref := range r.Panel.Refutations {
			if !r.refutationApplies(v, ref) {
				continue
			}
			key := fmt.Sprintf("%s:%d:%s:%s", ref.Slot, ref.Round, ref.Finding, ref.FindingSHA256)
			if !seen[key] {
				seen[key] = true
				out = append(out, ref)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Slot < out[j].Slot })
	return out
}

// VoteVerdict is the deterministic vote-only gate outcome of a tally
// (Spec 093 Req 12). It is the subset of the pre-complete hook's decision
// that depends ONLY on fs-derived panel state — registration validity,
// round consistency, verdict completeness, vetoes and discharged findings — and deliberately EXCLUDES the staleness (reviewed_head_sha)
// and dirty-tree checks, which require git the hook owns. The complete-side
// advisory tally (Req 13d) renders this so its "gate would PASS/BLOCK" line
// is computed by the SAME tally the hook consumes and can never disagree on
// the vote portion.
type VoteVerdict int

const (
	// VotePass means all vote terms hold, independently of freshness.
	VotePass VoteVerdict = iota
	// VoteBlock means the vote portion would block (incomplete, REJECT,
	// hard_block, unresolved findings, round mismatch, or malformed registration).
	VoteBlock
	// VoteAbandoned means the panel is a recorded abandonment — the gate
	// passes with a warning, not a block.
	VoteAbandoned
)

// VoteDecision renders the vote-only gate outcome plus a one-line summary
// (Spec 093 Req 13d). Staleness and dirty-tree are NOT considered here — a
// VotePass is necessary but not sufficient for the hook to Pass.
func (r *Result) VoteDecision() (VoteVerdict, string) {
	if r.Panel == nil {
		if r.PanelErr != nil {
			return VoteBlock, "panel registration unreadable"
		}
		return VotePass, "no registered panel"
	}
	p := r.Panel
	if err := r.intactError(); err != nil {
		return VoteBlock, err.Error()
	}
	round := r.LatestRound
	if round == 0 {
		round = p.Round
	}
	if p.Abandoned {
		reason := strings.TrimSpace(p.AbandonReason)
		if reason == "" {
			reason = "(no abandon_reason recorded)"
		}
		// R4: AbandonReason is agent-writable free text from panel.json —
		// escape before rendering.
		return VoteAbandoned, fmt.Sprintf("round %d abandoned: %s", round, termsafe.Escape(reason))
	}
	n := p.ExpectedReviewers
	if r.RoundMismatch {
		return VoteBlock, fmt.Sprintf("panel.json round %d disagrees with verdict files round %d", p.Round, r.LatestRound)
	}
	if !r.Complete() {
		return VoteBlock, fmt.Sprintf("round %d incomplete: %d/%d verdicts present", round, len(r.Verdicts), n)
	}
	if r.Rejects > 0 || len(r.HardBlocks) > 0 || r.InvalidCount() > 0 || r.unexpectedVeto() {
		return VoteBlock, fmt.Sprintf("round %d: %s recorded (%d/%d APPROVE)%s%s", round, r.vetoSummary(), r.Approves, n, r.unexpectedVetoNames(), r.invalidNames())
	}
	if !r.PassRule(true) {
		return VoteBlock, fmt.Sprintf("round %d: unresolved non-APPROVE verdict(s) from %s — %d/%d APPROVE", round, r.UnresolvedNames(), r.Approves, n)
	}
	return VotePass, fmt.Sprintf("round %d: %d/%d APPROVE, %d resolved", round, r.Approves, n, r.ResolvedCount())
}

// Tally reads a panel directory and reports its registration plus
// the verdict state of the filename-derived latest round.
//
// fs-only: zero git, zero bd, zero subprocesses. The error return is
// I/O-level only (the directory itself unreadable); per-file problems
// are reported in the Result (PanelErr, Malformed).
func Tally(dir string) (*Result, error) {
	return tally(dir, ReadLedger)
}

// TallyRecords tallies dir with verdict bytes from records, keyed by verdict
// file name. A record supplies the verdict of its name, with or without a
// file in dir. A file in dir that differs from its record is not counted, so
// a hand edit leaves the slot uncounted. A name that maps to nil has a stored
// record that fails its receipt hash: it is not counted, and no file in dir
// substitutes for it. The caller stores the records and checks their hashes.
// A nil records map gives the plain disk tally.
func TallyRecords(dir string, records map[string][]byte) (*Result, error) {
	return tallyWithPanel(dir, ReadLedger, nil, records)
}

// RecordSource gives the stored verdict records of a panel directory. A nil
// source, or a nil map, means the disk files only. An error means the
// records are required and cannot be read.
type RecordSource func(dir string) (map[string][]byte, error)

// For returns the records of dir, or nil for a nil source.
func (r RecordSource) For(dir string) (map[string][]byte, error) {
	if r == nil {
		return nil, nil
	}
	return r(dir)
}

// TallySource tallies dir with the records of source.
func TallySource(dir string, source RecordSource) (*Result, error) {
	records, err := source.For(dir)
	if err != nil {
		return nil, err
	}
	return TallyRecords(dir, records)
}

func tally(dir string, readLedger func(string) ([][]byte, error)) (*Result, error) {
	return tallyWithPanel(dir, readLedger, nil, nil)
}

func tallyWithPanel(dir string, readLedger func(string) ([][]byte, error), registered *Panel, records map[string][]byte, preparedNames ...string) (*Result, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("tally panel dir: %w", err)
	}

	lines, ledgerErr := readLedger(dir)
	res := &Result{Dir: abs, IntegrityErr: ledgerErr}

	// Registration.
	if registered != nil {
		res.Panel = registered
	}
	if _, statErr := os.Stat(filepath.Join(dir, FileName)); statErr == nil && registered == nil {
		reg := load(dir)
		if reg.Err != nil {
			res.PanelErr = reg.Err
		} else {
			p := reg.Panel
			res.Panel = &p
			field, checkErr := "", ledgerErr
			if checkErr == nil {
				field, checkErr = checkHandEditsFromLedger(dir, p, lines)
			}
			if checkErr != nil {
				res.IntegrityErr = checkErr
			} else if field != "" {
				res.IntegrityErr = fmt.Errorf("%s", field)
			}
		}
	}

	roster := map[string]bool{}
	if res.Panel != nil {
		for _, slot := range res.Panel.Roster {
			roster[slot.Slot] = true
		}
	}
	// Filename-derived rounds. Unrelated directories do not supply rounds.
	// A directory at a current roster verdict path is a damaged verdict.
	type vfile struct {
		name, slot string
		round      int
	}
	var vfiles []vfile
	names := map[string]bool{}
	type entry struct {
		name string
		dir  bool
	}
	var listed []entry
	for _, e := range entries {
		names[e.Name()] = true
		listed = append(listed, entry{name: e.Name(), dir: e.IsDir()})
	}
	// A stored record is the authority for its name. A file on disk with the
	// same name counts only when its bytes equal the record.
	onDisk := map[string]bool{}
	for name := range records {
		if names[name] {
			onDisk[name] = true
		} else {
			listed = append(listed, entry{name: name})
		}
	}
	sort.Slice(listed, func(i, j int) bool { return listed[i].name < listed[j].name })
	for _, e := range listed {
		m := verdictFileRE.FindStringSubmatch(e.name)
		if m == nil {
			continue
		}
		round, err := strconv.Atoi(m[2])
		if registered != nil && round != registered.Round {
			continue
		}
		if err != nil {
			continue // unreachable for \d+ short of overflow
		}
		if e.dir && (res.Panel == nil || round != res.Panel.Round || !roster[m[1]]) {
			continue
		}
		vfiles = append(vfiles, vfile{name: e.name, slot: m[1], round: round})
		if round > res.LatestRound {
			res.LatestRound = round
		}
	}

	if res.Panel != nil && res.LatestRound > 0 {
		res.RoundMismatch = res.Panel.Round != res.LatestRound
	}

	round, schemaErr := roundSchema(lines)
	if schemaErr != nil {
		res.IntegrityErr = schemaErr
	}
	res.VerdictSchema = round.VerdictSchema
	res.RoundReviewedHeadSHA = round.ReviewedHeadSHA
	var submissions map[string]SubmissionRecord
	var attempts map[string][]SlotAttempt
	if round.VerdictSchema == 2 {
		res.RoundMismatch = res.RoundMismatch || res.Panel != nil && res.Panel.Round != round.Round
		submissions, err = latestSubmissions(lines, res.LatestRound)
		if err != nil {
			return nil, err
		}
		attempts, err = slotAttempts(lines, res.LatestRound)
		if err != nil {
			return nil, err
		}
	}
	// Tally the latest round only.
	for _, vf := range vfiles {
		if vf.round != res.LatestRound {
			continue
		}
		offRoster := len(roster) > 0 && !roster[vf.slot]
		if data, ok := records[vf.name]; ok && data == nil {
			res.NotIn = append(res.NotIn, ExcludedVerdict{File: vf.name, Reason: "stored record does not match its receipt"})
			continue
		}
		preparedFile := len(preparedNames) > 0 && preparedNames[0] == vf.name
		if onDisk[vf.name] && !preparedFile && !fileMatchesRecord(filepath.Join(dir, vf.name), records[vf.name]) {
			res.NotIn = append(res.NotIn, ExcludedVerdict{File: vf.name, Reason: "file differs from the stored record"})
			continue
		}
		data, err := verdictBytes(dir, vf.name, round.VerdictSchema, records)
		if err != nil {
			if round.VerdictSchema != 2 {
				res.Malformed = append(res.Malformed, vf.name)
				continue
			}
			v := Verdict{Model: submissions[vf.slot].Model, File: vf.name, Slot: vf.slot, Round: vf.round, Verdict: "INVALID", Invalid: true, ReadError: err.Error()}
			if offRoster {
				res.Unexpected = append(res.Unexpected, v)
			} else {
				res.Verdicts = append(res.Verdicts, v)
			}
			continue
		}
		if round.VerdictSchema == 2 && !offRoster {
			sub := submissions[vf.slot]
			if sub.Seq == 0 {
				res.Unsubmitted = append(res.Unsubmitted, vf.name)
				continue
			}
			reason := ""
			switch {
			case findingHash(data) != sub.FileSHA256:
				reason = "file digest differs from the latest submission"
			case sub.Verdict == "VOID":
				reason = "void"
			case sub.Status != "final":
				reason = "draft"
			case !submissionClosed(sub, attempts[vf.slot]):
				reason = "later attempt is not closed"
			}
			if reason != "" {
				res.NotIn = append(res.NotIn, ExcludedVerdict{File: vf.name, Reason: reason})
				continue
			}
		}
		var vj verdictJSON
		if err := json.Unmarshal(data, &vj); err != nil {
			res.Malformed = append(res.Malformed, vf.name)
			continue
		}
		v := Verdict{
			Model:      submissions[vf.slot].Model,
			FileSHA256: findingHash(data),
			File:       vf.name,
			Slot:       vf.slot,
			Round:      vf.round,
			Verdict:    strings.ToUpper(strings.TrimSpace(vj.Verdict)),
			HardBlock:  vj.HardBlock,
		}
		var payload FindingVerdict
		payloadErr := json.Unmarshal(data, &payload)
		if round.VerdictSchema == 2 {
			if parsed, parseErr := ParseStoredVerdictV2(data); parseErr == nil {
				payload, payloadErr = parsed.FindingVerdict(), nil
				for i, item := range parsed.ConcreteChangesRequired {
					if item.ArtifactPath != "" {
						if v.ArtifactPaths == nil {
							v.ArtifactPaths = map[string]string{}
						}
						v.ArtifactPaths[fmt.Sprintf("ccr[%d]", i)] = item.ArtifactPath
					}
				}
			} else if !offRoster {
				res.Malformed = append(res.Malformed, vf.name)
				continue
			}
		}
		if payloadErr != nil {
			v.Invalid = v.Verdict == VerdictRequestChanges
		} else {
			findings, err := Findings(payload)
			v.Invalid = err != nil
			v.Findings = findings
			v.payload = &payload
			if slot, err := SlotFinding(payload); err == nil {
				v.SlotSHA256 = slot.SHA256
			}
		}
		if offRoster {
			res.Unexpected = append(res.Unexpected, v)
			continue
		}
		res.Verdicts = append(res.Verdicts, v)
		switch v.Verdict {
		case VerdictApprove:
			res.Approves++
		case VerdictReject:
			res.Rejects++
		}
		if v.HardBlock {
			res.HardBlocks = append(res.HardBlocks, v.Slot)
		}
	}
	sort.Slice(res.Verdicts, func(i, j int) bool { return res.Verdicts[i].Slot < res.Verdicts[j].Slot })
	sort.Strings(res.Malformed)
	sort.Strings(res.HardBlocks)

	if res.LatestRound > 0 {
		if _, err := os.Stat(filepath.Join(dir, ConsolidatedName(res.LatestRound))); err == nil {
			res.HasConsolidated = true
		}
	}

	return res, nil
}

// ReadSubmittedFindingVerdict reads only a counted v2 submission. Historical
// rounds retain their file-based finding contract.
func ReadSubmittedFindingVerdict(dir, slot string, round int) (FindingVerdict, error) {
	return ReadSubmittedFindingVerdictRecords(dir, slot, round, nil)
}

// ReadSubmittedFindingVerdictRecords reads a counted v2 submission as
// TallyRecords counts it: a stored record gives the bytes of its name. A nil
// records map reads the disk files only.
func ReadSubmittedFindingVerdictRecords(dir, slot string, round int, records map[string][]byte) (FindingVerdict, error) {
	res, err := TallyRecords(dir, records)
	if err != nil {
		return FindingVerdict{}, err
	}
	if res.VerdictSchema != 2 {
		return ReadFindingVerdict(dir, slot, round)
	}
	if res.IntegrityErr != nil {
		return FindingVerdict{}, res.IntegrityErr
	}
	for _, v := range res.Verdicts {
		if v.Slot == slot && v.Round == round && v.ReadError == "" {
			data, err := verdictBytes(dir, v.File, res.VerdictSchema, records)
			if err != nil {
				return FindingVerdict{}, err
			}
			parsed, err := ParseStoredVerdictV2(data)
			return parsed.FindingVerdict(), err
		}
	}
	return FindingVerdict{}, fmt.Errorf("slot has no counted submission in this round")
}

// ReviewerModel returns a roster member's submitted model when available,
// otherwise the registered model. Off-roster verdicts never supply identity.
func (r *Result) ReviewerModel(slot string) string {
	if r.Panel == nil {
		return ""
	}
	for _, s := range r.Panel.Roster {
		if s.Slot != slot {
			continue
		}
		for _, v := range r.Verdicts {
			if v.Slot == slot && v.Model != "" {
				return v.Model
			}
		}
		return s.Model
	}
	return ""
}

// TallyRegisteredRound reads the durable round and its votes after a gate freezes.
// Later snapshots and rebinds cannot replace the original registration.
func TallyRegisteredRound(dir, spec string, number int, subject string) (*Result, error) {
	return TallyRegisteredRoundRecords(dir, spec, number, subject, nil)
}

// TallyRegisteredRoundRecords is TallyRegisteredRound with verdict bytes from
// records, as for TallyRecords.
func TallyRegisteredRoundRecords(dir, spec string, number int, subject string, records map[string][]byte) (*Result, error) {
	lines, err := ReadLedger(dir)
	if err != nil {
		return nil, err
	}
	var registered *Panel
	filtered := [][]byte{}
	currentRound := 0
	for _, line := range lines {
		var event struct {
			Record string `json:"record"`
			Round  int    `json:"round"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, err
		}
		if event.Record == RecordRound {
			currentRound = event.Round
		}
		if event.Record == RecordAbandon && currentRound == number {
			filtered = append(filtered, line)
			continue
		}
		if event.Round != number {
			continue
		}
		if event.Record == RecordRound {
			var round RoundRecord
			if err := json.Unmarshal(line, &round); err != nil {
				return nil, err
			}
			if round.Spec != spec || round.ReviewedHeadSHA != subject {
				continue
			}
			registered = &Panel{Spec: round.Spec, BeadID: round.BeadID, Target: round.Target, Gate: round.Gate, Round: round.Round, Scope: round.Scope, VerdictSchema: round.VerdictSchema, ReviewedHeadSHA: round.ReviewedHeadSHA, SubjectDigest: round.SubjectDigest, Roster: round.Roster, ExpectedReviewers: round.ExpectedReviewers, ReviewerCountSource: round.ReviewerCountSource, Telemetry: round.Telemetry}
		}
		filtered = append(filtered, line)
	}
	if registered == nil {
		return nil, fmt.Errorf("registered passing round is absent")
	}
	for _, line := range filtered {
		var event struct {
			Record string `json:"record"`
		}
		if err := json.Unmarshal(line, &event); err != nil {
			return nil, err
		}
		switch event.Record {
		case RecordRefutation:
			var entry Refutation
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil, err
			}
			registered.Refutations = append(registered.Refutations, entry)
		case RecordDeferral:
			var entry Deferral
			if err := json.Unmarshal(line, &entry); err != nil {
				return nil, err
			}
			registered.Deferrals = append(registered.Deferrals, entry)
		case RecordAbandon:
			registered.Abandoned = true
		}
	}
	return tallyWithPanel(dir, func(string) ([][]byte, error) { return filtered, nil }, registered, records)
}

// fileMatchesRecord reports whether the file at path holds exactly the
// stored record bytes.
func fileMatchesRecord(path string, record []byte) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(record)) {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && findingHash(data) == findingHash(record)
}

// verdictBytes returns the verdict of name from records, or else from the
// file in dir. A caller checks first that a file beside a record matches it.
func verdictBytes(dir, name string, schema int, records map[string][]byte) ([]byte, error) {
	data, ok := records[name]
	if !ok {
		return ReadVerdictFile(filepath.Join(dir, name), schema)
	}
	if data == nil {
		return nil, fmt.Errorf("stored record does not match its receipt")
	}
	if schema == 2 && len(data) > MaxStoredVerdictBytes {
		return nil, fmt.Errorf("stored verdict exceeds %d bytes", MaxStoredVerdictBytes)
	}
	return data, nil
}
