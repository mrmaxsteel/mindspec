package instruct

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/gitutil"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

// Spec 093 Req 14 (open-panel-rounds block) + Req 15 (SessionStart
// auto-include). This is the human/agent-readable COMPANION to the
// `mindspec complete` panel gate: the gate BLOCKS, this INFORMS the
// agent where it stands before attempting it (FINDINGS item 8 —
// post-compaction panel-state recovery).
//
// Spec 110 R2 / ADR-0040: the decision itself is no longer a second
// copy here. verdict() below builds panel.GateFacts and delegates to
// the SINGLE home, panel.PanelGateDecision — the same function
// `mindspec complete`'s panel gate (internal/complete) enforces — so
// this block's "gate would PASS/BLOCK" line can never drift from the
// real gate's outcome. It still makes its own decision (no exit code,
// no enforcement); it just no longer reimplements one.
//
// Boundary: panel.Tally/Scan are fs-only (zero git). Staleness is a
// git comparison, so the CALLER resolves each panel's live branch SHA
// (one `git rev-parse bead/<id>` per bead panel) and hands it to the
// pure formatter below. The formatter itself makes zero subprocess
// calls and is fully unit-testable.

// PanelGateVerdict is the would-be pre-complete-hook outcome for one
// panel, derived without enforcing anything.
type PanelGateVerdict int

const (
	// GatePass — the gate would let `mindspec complete` through.
	GatePass PanelGateVerdict = iota
	// GateBlock — the gate would block `mindspec complete`.
	GateBlock
	// GateWarn — the gate would pass with a Warn (abandoned panels,
	// missing-ref pass-through); the complete proceeds but is audited.
	GateWarn
	// GateUnknown means that the gate state could not be read.
	GateUnknown
)

// PanelStateEntry is one panel's resolved state: the fs-derived tally
// plus the caller-resolved live branch SHA (the single git input). It
// is the formatter's pure input — build it from a panel.Result and a
// branch-SHA lookup, then format with no further I/O.
type PanelStateEntry struct {
	KernelVerdict *PanelGateVerdict
	KernelReason  string
	Notice        string
	// Slug is the panel directory basename (review/<slug>).
	Slug string
	// Tally is the fs-derived round/verdict state (panel.Tally).
	Tally *panel.Result

	// LiveBranchSHA is the current `git rev-parse bead/<bead-id>` of the
	// panel's bead branch, trimmed. Empty means the caller could not
	// resolve it: BranchMissing distinguishes "branch gone" (the
	// rerun-after-merge Pass-through case) from "not a bead panel /
	// not looked up".
	LiveBranchSHA string
	// BranchMissing is true when `git rev-parse bead/<id>` FAILED
	// because the branch no longer exists — the documented
	// rerun-after-merge case (Spec 093 Req 11 missing-ref semantics):
	// the gate passes through to complete's own idempotent handling.
	BranchMissing bool
	// Facts holds the complete gather-time snapshot, including subject errors.
	// nil supports callers that construct legacy entries from plain fields.
	Facts *panel.GateFacts
}

// errBranchGone is the sentinel gatherPanelState's GateIO.RevParse
// adapter returns to signal a resolved-missing bead branch. The
// injected BranchSHAResolver already made the one
// `git rev-parse bead/<id>` call and reports its outcome as a plain
// (sha, exists) pair with no error value of its own; the adapter
// manufactures this error so that result can still flow through the
// GateIO.IsRefNotFound seam panel.ResolveGateFacts expects (Spec 110
// R2). It carries no other meaning and must never be returned for
// anything but a confirmed "branch no longer exists".
var errBranchGone = errors.New("bead branch no longer exists")

// verdict computes the would-be gate decision and its one-line reason
// by delegating to panel.PanelGateDecision — the SAME decision
// `mindspec complete`'s panel gate enforces (Spec 110 R2, ADR-0040).
// This function used to be a second, independently-computed copy of
// that decision matrix (Spec 093 Reqs 11/12); it no longer carries any
// of that logic itself; it only builds panel.GateFacts from
// already-resolved fields (e.Tally + e.LiveBranchSHA/e.BranchMissing —
// gatherPanelState's ONE git call already happened before this entry
// was built) and maps the resulting panel.Decision.Action onto
// GatePass/GateWarn/GateBlock. PURE: no git, no fs, no subprocess — it
// does not call panel.ResolveGateFacts itself (that would re-Tally the
// directory from disk); that I/O belongs to gatherPanelState. It
// assumes e.Tally != nil.
func (e PanelStateEntry) verdict() (PanelGateVerdict, string) {
	if e.KernelVerdict != nil {
		return *e.KernelVerdict, e.KernelReason
	}
	r := e.Tally

	reg := panel.Registration{Dir: r.Dir, Err: r.PanelErr}
	if r.Panel != nil {
		reg.Panel = *r.Panel
	}

	facts := panel.GateFacts{Reg: &reg, Res: r}
	if e.Facts != nil {
		facts = *e.Facts
	} else if r.Panel != nil && r.Panel.IsBead() {
		facts.BeadID = *r.Panel.BeadID
		facts.HeadSHA = e.LiveBranchSHA
		facts.MissingRef = e.BranchMissing
	}

	d := panel.PanelGateDecision(facts)
	if d.Action == panel.Allow {
		return GatePass, fmt.Sprintf("%d/%d APPROVE, %d resolved; `mindspec complete` would proceed", r.Approves, r.ExpectedReviewers(), r.ResolvedCount())
	}
	return mapGateAction(d.Action), d.Message
}

// mapGateAction maps panel.GateAction — the single home's Allow/Warn/Block
// (Spec 110 R2) — onto this package's PanelGateVerdict (GatePass/GateWarn/
// GateBlock). panel.Allow is never passed in practice (verdict() handles it
// above, since only Allow needs a synthesized reason); any other/unknown
// value falls back to GatePass, matching panel.PanelGateDecision's own
// iota-zero-is-Allow convention.
func mapGateAction(a panel.GateAction) PanelGateVerdict {
	switch a {
	case panel.Block:
		return GateBlock
	case panel.Warn:
		return GateWarn
	default:
		return GatePass
	}
}

// renderPanelState formats the open-panel-rounds block (Spec 093
// Req 14) from already-resolved entries. PURE: no git, no fs, no
// subprocess — its inputs (tally + live SHA) are pre-resolved by the
// caller, which is what makes it unit-testable. Returns "" when there
// are no registered panels (the zero-cost / clean-state contract:
// callers append nothing).
func renderPanelState(entries []PanelStateEntry) string {
	if len(entries) == 0 {
		return ""
	}

	// Deterministic order by slug.
	sort.Slice(entries, func(i, j int) bool { return entries[i].Slug < entries[j].Slug })

	var b strings.Builder
	b.WriteString("## Open Panel Rounds\n\n")
	b.WriteString("Where each open review panel stands vs the `mindspec complete` gate. ")
	b.WriteString("This INFORMS; the `mindspec complete` gate ENFORCES.\n")

	for _, e := range entries {
		v, reason := e.verdict()
		b.WriteString("\n")
		b.WriteString(fmt.Sprintf("- **%s** — %s\n", termsafe.Escape(e.Slug), gateLabel(v)))
		b.WriteString(fmt.Sprintf("  - %s\n", reason))
		if e.Notice != "" {
			b.WriteString("  - " + e.Notice + "\n")
		}
		if e.Tally != nil && e.Tally.Panel != nil {
			b.WriteString("  - " + panel.RuleLine(e.Tally) + "\n")
			if notice := panel.LegacyThresholdNotice(e.Tally.Panel); notice != "" {
				b.WriteString("  - " + notice + "\n")
			}
			if e.Tally.HasConsolidated {
				b.WriteString(fmt.Sprintf("  - %s is present (feed it to /ms-bead-fix)\n",
					panel.ConsolidatedName(e.Tally.LatestRound)))
			}
		}
	}

	return b.String()
}

// gateLabel renders the would-be verdict as the "gate would …" line
// computed by the same panel.Tally the hook uses.
func gateLabel(v PanelGateVerdict) string {
	switch v {
	case GatePass:
		return "gate would PASS"
	case GateWarn:
		return "gate would PASS (with Warn)"
	case GateUnknown:
		return "gate state is unknown"
	default:
		return "gate would BLOCK"
	}
}

// BranchSHAResolver resolves the live SHA of a bead branch
// (`git rev-parse bead/<bead-id>`). It returns (sha, exists): exists ==
// false means the branch is gone (the rerun-after-merge Pass-through).
// Injected so gatherPanelState stays testable and the single git input
// is explicit (Spec 093 Req 11 / ADR-0030 subprocess budget).
type BranchSHAResolver func(beadID string) (sha string, exists bool)

// HasIncompletePanel reports whether any registered panel under the
// given roots has an incomplete latest round (Spec 093 Req 15
// auto-include condition). It is fs-only (panel.Scan + panel.Tally,
// zero git, zero bd) — the ONLY work the SessionStart hook performs
// outside the auto-include branch, so a session with no open panel pays
// just one glob + stat per panel dir and adds zero git/bd subprocess
// cost (12s budget). A registered-but-malformed panel counts as
// incomplete (it needs the agent's attention, and surfacing it is
// cheaper than silently dropping it).
func HasIncompletePanel(roots ...string) bool {
	for _, reg := range panel.Scan(roots...) {
		res, err := panel.Tally(reg.Dir)
		if err != nil {
			continue
		}
		if res.PanelErr != nil {
			return true
		}
		if !res.Complete() {
			return true
		}
	}
	return false
}

// gatherPanelState scans the given roots for registered panels and
// builds one PanelStateEntry per panel. Bead refs use resolve; non-bead
// targets use the executor. Each SHA mismatch with a recorded digest adds
// one subject-tree read. Scan/Tally remain zero-git. All panels route
// through panel.ResolveGateFacts — the single
// home (Spec 110 R2) — rather than a second ad hoc Tally+resolve combo,
// so the tally + staleness facts verdict() consumes are sourced
// identically to the `mindspec complete` panel gate's own wiring
// (internal/complete's panelGate/panelAdvisory). Returns nil when no
// panels are registered (zero added cost — the caller appends
// nothing).
func gatherPanelState(resolve BranchSHAResolver, roots ...string) []PanelStateEntry {
	regs := panel.Scan(roots...)
	if len(regs) == 0 {
		return nil
	}
	var entries []PanelStateEntry
	states := map[string]*kernel.State{}
	stateErrors := map[string]error{}
	read := map[string]bool{}
	for _, reg := range regs {
		notice := ""
		if reg.Err == nil && reg.Panel.Spec != "" && (reg.Panel.Gate == "bead" || reg.Panel.Gate == "final_review") {
			spec := reg.Panel.Spec
			if !read[spec] {
				read[spec] = true
				states[spec], stateErrors[spec] = instructKernelStateFn(roots[0], spec)
			}
			state, stateErr := states[spec], stateErrors[spec]
			if stateErr != nil {
				notice = "notice: kernel panel state is unavailable: " + termsafe.Escape(stateErr.Error())
			}
			if stateErr == nil && state != nil && state.Enrolled || stateErr != nil && reg.Panel.Orchestrated {
				// The display counts the stored slot verdicts, as the gate does.
				res, err := kernel.PanelTally(state, reg.Dir)
				if err != nil {
					continue
				}
				verdict, reason := GateUnknown, notice
				if stateErr == nil && state != nil && state.Enrolled {
					gate := state.Epic + ".final"
					if reg.Panel.IsBead() {
						gate = kernel.GateBase(*reg.Panel.BeadID)
					}
					if err := kernel.CheckPassedGate(*state, gate); err == nil {
						verdict, reason = GatePass, "kernel gate passed; completion can proceed"
					} else {
						verdict, reason = GateBlock, termsafe.Escape(err.Error())
					}
				}
				entries = append(entries, PanelStateEntry{Slug: reg.Slug(), Tally: res, KernelVerdict: &verdict, KernelReason: reason})
				continue
			}
		}
		if reg.Err == nil && (!reg.Panel.IsBead() || resolve != nil) {
			beadID := ""
			if reg.Panel.IsBead() {
				beadID = *reg.Panel.BeadID
			}
			scanRoot := panel.PanelDirScanRoot(reg.Dir)
			// The GateIO adapts the injected BranchSHAResolver's plain
			// (sha, exists) return into the seam ResolveGateFacts
			// expects. Worktree always reports absent — instruct has
			// never done dirty-tree detection (a read-only snapshot),
			// so that leg (and its `git status --porcelain` cost) stays
			// inert; Status is therefore never invoked and left nil.
			facts := panel.ResolveGateFacts(reg, beadID, scanRoot, panel.GateIO{
				SpecDir: filepath.Join(workspace.SpecsDir(roots[0]), reg.Panel.Spec),
				SubjectTree: panel.DocumentSubjectTreeReader(reg.Panel.Gate, panel.PanelSpecDir(reg.Dir, filepath.Join(workspace.SpecsDir(roots[0]), reg.Panel.Spec)), (&executor.MindspecExecutor{}).LsTree, func(workdir, ref, name string) ([]byte, error) {
					return executor.NewMindspecExecutor(workdir).FileAtRef(ref, name)
				}),
				RevParse: func(workdir, _ string) (string, error) {
					if !reg.Panel.IsBead() {
						exec := &executor.MindspecExecutor{}
						return panel.ResolveSubjectHead(reg.Panel, workdir, func(specID string) (string, error) {
							return workspace.SpecBranch(specID)
						}, exec.RevParseRef, exec.ExactRefExists, exec.IsRefNotFound)
					}
					sha, exists := resolve(beadID)
					if !exists {
						return "", errBranchGone
					}
					return sha, nil
				},
				IsRefNotFound: func(err error) bool {
					return errors.Is(err, errBranchGone) || (&executor.MindspecExecutor{}).IsRefNotFound(err)
				},
				Worktree: func() string { return "" },
			})
			if facts.Res == nil {
				continue // directory unreadable, same skip as the plain-Tally path
			}
			entries = append(entries, PanelStateEntry{
				Facts:         &facts,
				Notice:        notice,
				Slug:          reg.Slug(),
				Tally:         facts.Res,
				LiveBranchSHA: facts.HeadSHA,
				BranchMissing: facts.MissingRef,
			})
			continue
		}

		res, err := panel.Tally(reg.Dir)
		if err != nil {
			continue
		}
		entries = append(entries, PanelStateEntry{Slug: reg.Slug(), Tally: res, Notice: notice})
	}
	return entries
}

// instructKernelStateFn reads enrollment and gate receipts without reducing them.
var instructKernelStateFn = func(root, spec string) (*kernel.State, error) {
	if err := idvalidate.SpecID(spec); err != nil {
		return nil, err
	}
	available := os.Getenv("BEADS_DIR") != ""
	for _, name := range []string{"config.yaml", "metadata.json", "dolt", "beads.db", "redirect"} {
		if _, err := os.Stat(filepath.Join(root, ".beads", name)); err == nil {
			available = true
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if !available {
		return nil, nil
	}
	store := kernel.NewStore(root, "", nil)
	store.Spec = spec
	rows, err := store.All()
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Type != "epic" {
			continue
		}
		id, err := phase.ResolveSpec(phase.EpicInfo{ID: r.ID, Title: r.Title, Metadata: r.Metadata})
		if err != nil || id != spec {
			continue
		}
		dir := filepath.Join(workspace.SpecsDir(root), spec)
		store.Epic = r.ID
		s, err := kernel.ReadState(store, spec, dir)
		if err != nil {
			return nil, err
		}
		if s.Enrolled {
			return &s, nil
		}
	}
	return nil, nil
}

// --- In-progress-beads block (Spec 093 Req 14 bullet 1) ----------------
//
// Lists the IN_PROGRESS beads of the active epics with their worktree
// path and last-commit summary, CAPPED at the active bead + at most 3
// other in-progress beads (deterministic bd-id order); the remainder is
// summarized as "… and N more (no git detail)". The cap bounds the git
// subprocess fan-out per ADR-0030 (Req 14 budget): only the capped beads
// get a `git log -1 --oneline` call.

// inProgressDetailCap is the number of in-progress beads that get full
// git detail: the active bead + at most 3 others (Spec 093 Req 14
// bullet 1 / AC L1098-1099 — "6 in-progress beads → git detail for
// active+3 only"). The 4th..Nth are summarized.
const inProgressDetailCap = 4

// BeadStateEntry is one in-progress bead's resolved display state: the
// caller (gatherInProgressBeads) fills Worktree + LastCommit by reading
// git/bd, so the renderInProgressBeads formatter stays pure and
// directly unit-testable (the cap-test target).
type BeadStateEntry struct {
	// ID is the bead ID (bd id), e.g. "mindspec-cter.5".
	ID string
	// Title is the bead's title (best-effort; may be empty).
	Title string
	// Worktree is the resolved worktree path, or "" if none is checked
	// out for this bead.
	Worktree string
	// LastCommit is the `git log -1 --oneline bead/<id>` summary, or ""
	// when the branch is unresolved / beyond the detail cap.
	LastCommit string
	// Active marks the currently-claimed bead; it always sorts first and
	// always receives git detail (never summarized away by the cap).
	Active bool
}

// renderInProgressBeads formats the in-progress-beads block (Spec 093
// Req 14 bullet 1) from already-resolved entries. PURE: no git/bd/fs —
// its inputs are pre-resolved by gatherInProgressBeads, which is what
// makes the cap directly testable. Returns "" when there are no
// in-progress beads (zero-cost contract). The caller passes entries in
// the order they should render; this formatter applies the active+3 cap
// and summarizes the remainder.
func renderInProgressBeads(entries []BeadStateEntry) string {
	if len(entries) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString("## In-Progress Beads\n\n")
	b.WriteString("Claimed beads (IN_PROGRESS) with their worktree and last commit. ")
	b.WriteString("Git detail is capped at the active bead + 3 others.\n")

	for i, e := range entries {
		if i >= inProgressDetailCap {
			break
		}
		b.WriteString("\n")
		label := termsafe.Escape(e.ID)
		if e.Active {
			label += " (active)"
		}
		if e.Title != "" {
			b.WriteString(fmt.Sprintf("- **%s** — %s\n", label, termsafe.Escape(e.Title)))
		} else {
			b.WriteString(fmt.Sprintf("- **%s**\n", label))
		}
		if e.Worktree != "" {
			b.WriteString(fmt.Sprintf("  - worktree: `%s`\n", termsafe.Escape(e.Worktree)))
		} else {
			b.WriteString("  - worktree: (none checked out)\n")
		}
		if e.LastCommit != "" {
			b.WriteString(fmt.Sprintf("  - last commit: %s\n", termsafe.Escape(e.LastCommit)))
		} else {
			b.WriteString("  - last commit: (branch unresolved)\n")
		}
	}

	// Remainder beyond the cap → one summary line, no git detail (Spec
	// 093 Req 14 bullet 1 / AC L1098-1099 verbatim wording).
	if remainder := len(entries) - inProgressDetailCap; remainder > 0 {
		b.WriteString(fmt.Sprintf("\n- … and %d more (no git detail)\n", remainder))
	}

	return b.String()
}

// inProgressBead is the minimal bd shape gatherInProgressBeads decodes
// from `bd list --status=in_progress`.
type inProgressBead struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// inProgressLister returns the in-progress beads of the active epics, in
// deterministic bd-id order. Injected so gatherInProgressBeads is
// testable without bd.
type inProgressLister func() ([]inProgressBead, error)

// beadLastCommitFn resolves the `git log -1 --oneline bead/<id>` summary
// for a bead. Injected (defaults to git) so the gatherer is testable and
// the single git fan-out point is explicit (Req 14 cap budget).
type beadLastCommitFn func(beadID string) string

// gitBeadLastCommit is the production beadLastCommitFn: the one-line tip
// summary of bead/<id>, or "" when the branch is unresolved.
func gitBeadLastCommit(beadID string) string {
	beadBranch, err := workspace.BeadBranch(beadID)
	if err != nil {
		// Gate-all-ids (ADR-0042 §1): beadID is bd-sourced and
		// agent-writable — a malformed id degrades to the existing
		// unresolved-branch semantics (no git detail) rather than
		// composing a hostile branch name.
		return ""
	}
	line, err := gitutil.LogOneline("", beadBranch)
	if err != nil {
		return ""
	}
	return line
}

// gatherInProgressBeads builds the (capped) BeadStateEntry list for the
// in-progress-beads block. It is the IO half (bd list + worktree scan +
// git log); the pure renderInProgressBeads does the formatting and cap.
//
// Ordering (Spec 093 Req 14 bullet 1): the active bead first, then the
// other in-progress beads in deterministic bd-id order. The git
// last-commit lookup runs ONLY for the active bead + the first 3 others
// (inProgressDetailCap) — the remainder carries no git detail, bounding
// the subprocess fan-out (ADR-0030). Worktree resolution reuses
// resolveBeadWorktree (the existing helper) and is likewise capped.
func gatherInProgressBeads(list inProgressLister, lastCommit beadLastCommitFn, activeBead string) []BeadStateEntry {
	beads, err := list()
	if err != nil || len(beads) == 0 {
		return nil
	}

	// Deterministic bd-id order, then float the active bead to the front
	// so it always lands inside the detail cap (Req 14).
	sort.Slice(beads, func(i, j int) bool { return beads[i].ID < beads[j].ID })
	sort.SliceStable(beads, func(i, j int) bool {
		return beads[i].ID == activeBead && beads[j].ID != activeBead
	})

	entries := make([]BeadStateEntry, 0, len(beads))
	for i, bd := range beads {
		e := BeadStateEntry{ID: bd.ID, Title: bd.Title, Active: bd.ID == activeBead && activeBead != ""}
		// Resolve worktree + last commit ONLY within the detail cap; the
		// summarized remainder pays no git/worktree cost (Req 14 budget).
		if i < inProgressDetailCap {
			e.Worktree = resolveBeadWorktree(bd.ID)
			if lastCommit != nil {
				e.LastCommit = lastCommit(bd.ID)
			}
		}
		entries = append(entries, e)
	}
	return entries
}

// activeEpicInProgressLister is the production inProgressLister: it lists
// the in-progress children of the active (open/in_progress) epics via
// the shared phase.Cache (PERF-1 — reuses the cache's epic/children bd
// calls rather than issuing a fresh `bd list`), deduping by id.
func activeEpicInProgressLister(cache *phase.Cache) inProgressLister {
	return func() ([]inProgressBead, error) {
		epics, err := cache.ActiveEpics()
		if err != nil {
			return nil, err
		}
		seen := make(map[string]bool)
		var out []inProgressBead
		for _, ep := range epics {
			kids, err := cache.GetChildren(ep.ID)
			if err != nil {
				continue
			}
			for _, k := range kids {
				if strings.EqualFold(strings.TrimSpace(k.Status), "in_progress") && !seen[k.ID] {
					seen[k.ID] = true
					out = append(out, inProgressBead{ID: k.ID, Title: k.Title})
				}
			}
		}
		return out, nil
	}
}

// --- Stale-agent-worktrees block (Spec 093 Req 14 bullet 3) ------------
//
// Spec 093 Req 14 criterion (verbatim): "Stale agent worktrees:
// `bead.WorktreeList()` filtered to `.worktrees/worktree-*` without a
// matching in-progress bead, plus dir-scan of `.claude/worktrees/agent-*`."
// A worktree is STALE when it is a bead worktree (path basename starts
// with worktree-) whose bead is NOT among the currently in-progress
// beads — i.e. left behind after a merge/abandon — OR an
// agent-scratch dir under .claude/worktrees/agent-*.

// StaleWorktreeEntry is one stale worktree: its display path plus the
// source that flagged it (so the render can hint at cleanup).
type StaleWorktreeEntry struct {
	// Path is the worktree directory path.
	Path string
	// Source is "worktree-list" (a bead.WorktreeList entry with no
	// matching in-progress bead) or "agent-scan" (a .claude/worktrees/
	// agent-* dir).
	Source string
}

// renderStaleWorktrees formats the stale-agent-worktrees block (Spec 093
// Req 14 bullet 3) from already-resolved entries. PURE: no fs/bd — the
// scan is done by gatherStaleWorktrees. Returns "" when none are stale.
func renderStaleWorktrees(entries []StaleWorktreeEntry) string {
	if len(entries) == 0 {
		return ""
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	var b strings.Builder
	b.WriteString("## Stale Agent Worktrees\n\n")
	b.WriteString("Bead worktrees with no matching in-progress bead, plus `.claude/worktrees/agent-*` scratch dirs — ")
	b.WriteString("candidates for cleanup (left behind after a merge/abandon).\n\n")

	for _, e := range entries {
		b.WriteString(fmt.Sprintf("- `%s` (%s)\n", termsafe.Escape(e.Path), e.Source))
	}

	return b.String()
}

// worktreeLister returns the bd-known worktrees. Injected (defaults to
// bead.WorktreeList) so gatherStaleWorktrees is testable without bd.
type worktreeLister func() ([]bead.WorktreeListEntry, error)

// gatherStaleWorktrees implements the Req 14 bullet-3 criterion: scan
// bead.WorktreeList() for `worktree-*` entries (BeadWorktreePrefix) whose
// bead is not currently in-progress, then dir-scan `.claude/worktrees/
// agent-*` under each root. inProgressIDs is the set of currently
// in-progress bead IDs (from the same gather pass). roots are the scan
// roots (worktree + main). Returns nil when nothing is stale.
func gatherStaleWorktrees(list worktreeLister, inProgressIDs map[string]bool, roots ...string) []StaleWorktreeEntry {
	var entries []StaleWorktreeEntry
	seen := make(map[string]bool)

	// (a) bead.WorktreeList() filtered to worktree-* without a matching
	// in-progress bead.
	if list != nil {
		if wts, err := list(); err == nil {
			for _, wt := range wts {
				if wt.IsMain {
					continue
				}
				base := filepath.Base(wt.Path)
				// Bead worktrees are "worktree-<beadID>"; spec worktrees
				// ("worktree-spec-...") are NOT bead worktrees and are not
				// stale-agent candidates (Req 14 targets bead worktrees).
				if !strings.HasPrefix(base, workspace.BeadWorktreePrefix) ||
					strings.HasPrefix(base, workspace.SpecWorktreePrefix) {
					continue
				}
				// Reverse-derivation gate (ADR-0042 §1 reverse, AC-23):
				// beadID is parsed back OUT of an agent-creatable on-disk
				// worktree directory name. A malformed result is
				// discarded — never matched as a bead ID against
				// inProgressIDs — while the entry's PATH still renders
				// (escaped per R4) as a stale-worktree candidate below.
				beadID := strings.TrimPrefix(base, workspace.BeadWorktreePrefix)
				if idvalidate.BeadID(beadID) != nil {
					beadID = ""
				}
				if beadID != "" && inProgressIDs[beadID] {
					continue // has a live in-progress bead → not stale
				}
				if !seen[wt.Path] {
					seen[wt.Path] = true
					entries = append(entries, StaleWorktreeEntry{Path: wt.Path, Source: "worktree-list"})
				}
			}
		}
	}

	// (b) dir-scan of .claude/worktrees/agent-* under each root.
	for _, root := range roots {
		if root == "" {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(root, ".claude", "worktrees", "agent-*"))
		if err != nil {
			continue
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || !info.IsDir() {
				continue
			}
			if !seen[m] {
				seen[m] = true
				entries = append(entries, StaleWorktreeEntry{Path: m, Source: "agent-scan"})
			}
		}
	}

	return entries
}

// --- Composite Panel/Subagent State block (Spec 093 Reqs 14-15) --------

// buildPanelStateBlock is the IO entrypoint for the full Panel/Subagent
// State block (Spec 093 Reqs 14-15): it gathers the three sub-blocks
// (each via its own injected-resolver gatherer) and composes them. It is
// a package-level var so the Req-15 stub-guard test can install a
// call-counting fake and prove it is invoked exactly once when
// --panel-state is requested and NEVER when it is not (zero git/bd
// subprocess attributable to panel-state on a panel-less session).
var buildPanelStateBlock = func(cache *phase.Cache, mainRoot, activeWorktree, activeBead string) string {
	roots := panelScanRoots(mainRoot, activeWorktree)

	inProgress := gatherInProgressBeads(
		activeEpicInProgressLister(cache), gitBeadLastCommit, activeBead)
	inProgressIDs := make(map[string]bool, len(inProgress))
	for _, e := range inProgress {
		inProgressIDs[e.ID] = true
	}

	panels := gatherPanelState(liveBranchSHA, roots...)
	stale := gatherStaleWorktrees(bead.WorktreeList, inProgressIDs, roots...)

	return renderFullPanelState(inProgress, panels, stale)
}

// renderFullPanelState composes the three Req-14 sub-blocks under a
// single "Panel/Subagent State" heading (Spec 093 Req 15 AC L1100-1103):
// in-progress beads, open panel rounds, and stale agent worktrees. PURE:
// every sub-block is rendered from pre-resolved inputs. Returns "" when
// all three sub-blocks are empty (zero-cost / clean-state contract — the
// caller appends nothing).
func renderFullPanelState(inProgress []BeadStateEntry, panels []PanelStateEntry, stale []StaleWorktreeEntry) string {
	ip := renderInProgressBeads(inProgress)
	op := renderPanelState(panels)
	sw := renderStaleWorktrees(stale)
	if ip == "" && op == "" && sw == "" {
		return ""
	}

	var b strings.Builder
	b.WriteString("# Panel/Subagent State\n\n")
	b.WriteString("Recovery snapshot of in-flight panels and worktrees (post-compaction; Reqs 14-15). ")
	b.WriteString("This INFORMS; the `mindspec complete` gate ENFORCES.\n")

	for _, sub := range []string{ip, op, sw} {
		if sub != "" {
			b.WriteString("\n")
			b.WriteString(sub)
		}
	}

	return b.String()
}

// PanelState renders the current panel snapshot without resolving lifecycle
// mode or querying Beads. Its gate decisions use the same facts as complete.
func PanelState(roots ...string) string {
	return renderPanelState(gatherPanelState(liveBranchSHA, roots...))
}
