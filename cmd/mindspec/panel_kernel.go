package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/frontmatter"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/validate"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
	"github.com/spf13/cobra"
)

func panelStoreFailure(err error) error {
	return guard.NewFailure("panel tracker store is unavailable: "+termsafe.Escape(err.Error()), "restore the tracker store and bd on PATH, then run bd list --all --json")
}

func panelDispositionView(root string, res *panel.Result) (*panel.Result, bool, error) {
	if res.Panel == nil || (res.Panel.Gate != "bead" && res.Panel.Gate != "final_review") {
		return res, false, nil
	}
	s, err := panelKernelStateFn(root, res.Panel.Spec)
	if err != nil && !res.Panel.Orchestrated {
		// A tracker failure on a panel that is not orchestrated keeps the
		// disk view, as panelStateRecords does.
		return res, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if s == nil || !s.Enrolled {
		return res, false, nil
	}
	gate := kernelPanelGate(*s, *res.Panel)
	return kernel.FilterDispositions(*s, gateBase(*s, gate), res), true, nil
}

func panelHasEnrollment(root, spec string) bool {
	roots := []string{root, filepath.Join(root, ".mindspec")}
	entries, _ := os.ReadDir(workspace.SpecsDir(root))
	for _, entry := range entries {
		if entry.IsDir() && idvalidate.SpecID(entry.Name()) == nil {
			roots = append(roots, filepath.Join(workspace.SpecsDir(root), entry.Name()))
		}
	}
	for _, reg := range panel.Scan(roots...) {
		if reg.Err == nil && reg.Panel.Orchestrated && (spec == "" || reg.Panel.Spec == spec) {
			return true
		}
	}
	return false
}

// panelCountsDocumentRounds keeps document review available without the tracker.
func panelCountsDocumentRounds(root, specDir, spec string) bool {
	if !strings.EqualFold(frontmatter.StatusFromPath(filepath.Join(specDir, "plan.md")), "Approved") {
		return true
	}
	if panelHasEnrollment(root, spec) {
		return true
	}
	// An approved plan without a local witness may still be enrolled in the store.
	// A failed lookup does not prevent document review.
	s, err := panelKernelStateFn(root, spec)
	return err == nil && s != nil && s.Enrolled
}

// panelKernelStateFn resolves enrollment without changing the store.
var panelKernelStateFn = readPanelKernelState

func readPanelKernelState(root, spec string) (*kernel.State, error) {
	// Linked worktrees share the tracker in the main checkout, even when
	// root pins a spec checkout for config and validation.
	storeRoot := workspace.MainWorktreeRoot(root)
	available := os.Getenv("BEADS_DIR") != ""
	for _, name := range []string{"config.yaml", "metadata.json", "dolt", "beads.db", "redirect"} {
		if _, err := os.Stat(filepath.Join(storeRoot, ".beads", name)); err == nil {
			available = true
		} else if !os.IsNotExist(err) {
			return nil, panelStoreFailure(err)
		}
	}
	if !available {
		if panelHasEnrollment(root, spec) {
			return nil, panelStoreFailure(fmt.Errorf("the enrolled panel requires its tracker store"))
		}
		return nil, nil
	}
	states, err := probeKernelStates(root, spec, "")
	if err != nil {
		var failure *termsafe.Failure
		if errors.As(err, &failure) {
			return nil, err
		}
		return nil, panelStoreFailure(err)
	}

	if len(states) == 0 {
		return nil, nil
	}
	if len(states) != 1 {
		return nil, panelVerbFailure(fmt.Errorf("select one enrolled spec with --spec"))
	}
	return &states[0], nil
}

func gateBase(s kernel.State, gate string) string {
	t, _, _ := s.Records[gate].Tuple()
	return t.Gate
}
func kernelPanelGate(s kernel.State, p panel.Panel) string {
	base := s.Epic + ".final"
	if p.BeadID != nil {
		base = *p.BeadID + ".review"
	}
	best, attempt := base, 0
	for _, id := range s.Gates {
		t, _, _ := s.Records[id].Tuple()
		receipt, _, _ := kernel.Decode[kernel.Receipt](s.Records[id].Metadata, kernel.KeyClose)
		if t.Gate == base && t.Attempt > attempt && !(s.Records[id].Status == "closed" && receipt.Kind == "superseded") {
			best, attempt = id, t.Attempt
		}
	}
	return best
}
func panelKernelGuard(s kernel.State, gate string, limit bool) error {
	if s.Halted() {
		for id, a := range s.Answers() {
			if a.Option == "halt" {
				return guard.NewFailure(fmt.Sprintf("spec is halted by %s", termsafe.Escape(id)), "mindspec next-action")
			}
		}
	}
	if len(s.Collisions) > 0 {
		return panelVerbFailure(fmt.Errorf("id-collision: %s; remove that bead with bd", s.Collisions[0]))
	}
	for _, r := range s.OpenDecisions() {
		t, _, _ := r.Tuple()
		if t.Gate == gateBase(s, gate) && (t.Cause != "limit" || limit) {
			decision, _, err := kernel.Decode[kernel.DecisionRecord](r.Metadata, kernel.KeyDecision)
			if err != nil {
				return panelVerbFailure(err)
			}
			answer := ""
			for _, option := range decision.Options {
				answer = option
				if option != "halt" {
					break
				}
			}
			if answer == "continue:<n>" {
				answer = "continue:1"
			}
			return guard.NewFailure(fmt.Sprintf("answer decision %s first", r.Key()), fmt.Sprintf("mindspec submit %s --answer %s", r.Key(), answer))
		}
	}
	return nil
}
func refreshPanelState(s kernel.State) (kernel.State, error) {
	return kernel.ReadState(s.Store, s.SpecID, s.SpecDir)
}

// panelCreateKernelGate selects lifecycle shorthand from the approved spec tree.
// It reads tracker state to check enrollment for an inferred final review.
func panelCreateKernelGate(root, slug, spec, target, item string) string {
	if item != "" || strings.HasPrefix(target, "bead/") {
		return "bead"
	}
	if n, err := strconv.Atoi(slug); err == nil && n > 0 {
		return "bead"
	}
	if spec != "" && slug == spec {
		return "final_review"
	}
	specIDs := []string{}
	if spec != "" {
		if idvalidate.SpecID(spec) != nil {
			return ""
		}
		specIDs = append(specIDs, spec)
	} else {
		roots := []string{root}
		entries, _ := os.ReadDir(workspace.DefaultWorktreesDir(root))
		for _, entry := range entries {
			if entry.IsDir() {
				roots = append(roots, filepath.Join(workspace.DefaultWorktreesDir(root), entry.Name()))
			}
		}
		seen := map[string]bool{}
		for _, tree := range roots {
			entries, _ := os.ReadDir(workspace.SpecsDir(tree))
			for _, entry := range entries {
				if entry.IsDir() && idvalidate.SpecID(entry.Name()) == nil && !seen[entry.Name()] {
					specIDs = append(specIDs, entry.Name())
					seen[entry.Name()] = true
				}
			}
		}
	}
	dirs := []string{}
	for _, id := range specIDs {
		if dir, err := workspace.SpecDir(root, id); err == nil {
			dirs = append(dirs, dir)
		}
	}
	for _, dir := range dirs {
		if slug == filepath.Base(dir) {
			s, err := panelKernelStateFn(root, slug)
			if err != nil || s != nil && s.Enrolled && s.SpecID == slug {
				return "final_review"
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "plan.md"))
		if err != nil {
			continue
		}
		fm, err := validate.ParsePlanFrontmatter(string(data))
		if err != nil {
			continue
		}
		for _, id := range fm.BeadIDs {
			if slug == id {
				return "bead"
			}
		}
	}
	return ""
}

func tryKernelPanelCreate(cmd *cobra.Command, slug, spec, kind string) (bool, error) {
	if kind != "" && kind != "bead" && kind != "final_review" {
		return false, nil
	}
	root, err := findPanelRoot(config.IsolationRootFor)
	if err != nil {
		return false, nil
	}
	if kind == "" {
		target, _ := cmd.Flags().GetString("target")
		item, _ := cmd.Flags().GetString("bead")
		kind = panelCreateKernelGate(root, slug, spec, target, item)
		if kind == "final_review" && spec == "" {
			spec = slug
		}
		if kind == "" {
			return false, nil
		}
	}
	s, err := panelKernelStateFn(root, spec)
	if err != nil {
		return true, err
	}
	if s == nil {
		return false, nil
	}
	if cmd.Flags().Changed("brief-file") {
		return true, guard.NewFailure("--brief-file is not accepted for a kernel gate; the binary renders its brief", "rerun panel create without --brief-file")
	}
	return true, func() error {
		fresh, e := refreshPanelState(*s)
		if e != nil {
			return e
		}
		s = &fresh
		target, _ := cmd.Flags().GetString("target")
		item, _ := cmd.Flags().GetString("bead")
		if item == "" && strings.HasPrefix(target, "bead/") {
			derived, err := panel.CreateBeadID("bead", target, "")
			if err != nil {
				return panelVerbFailure(err)
			}
			item = *derived
		}
		if item == "" && kind != "final_review" {
			for i, id := range s.Items {
				if slug == id || slug == strconv.Itoa(i+1) {
					item = id
					break
				}
			}
		}
		if item == "" && kind != "final_review" && slug != s.SpecID {
			return panelVerbFailure(fmt.Errorf("select a recorded work item or the final review gate"))
		}
		if kind == "final_review" && item != "" {
			return panelVerbFailure(fmt.Errorf("--bead is only valid for a bead gate"))
		}
		if kind == "bead" && item == "" {
			return panelVerbFailure(fmt.Errorf("a bead gate requires a recorded work item"))
		}
		p := panel.Panel{Gate: "final_review"}
		expected, e := workspace.SpecBranch(s.SpecID)
		if e != nil {
			return panelVerbFailure(e)
		}
		if item != "" {
			found := false
			for _, id := range s.Items {
				found = found || id == item
			}
			if !found {
				return panelVerbFailure(fmt.Errorf("work item is not in the approved plan"))
			}
			p.BeadID = &item
			p.Gate = "bead"
			expected, e = workspace.BeadBranch(item)
			if e != nil {
				return panelVerbFailure(e)
			}
		}
		gate := kernelPanelGate(*s, p)
		if e = panelKernelGuard(*s, gate, true); e != nil {
			return e
		}
		if target != "" && target != expected {
			return panelVerbFailure(fmt.Errorf("target must be %s", expected))
		}
		// An interrupted create must check its original inputs before any
		// reducer write. In particular, a raw close must not create a retry.
		_, publishedBefore, e := kernel.GateRounds(*s, gate)
		if e != nil {
			return e
		}
		beforeRound, authorized, e := kernel.Decode[kernel.GateRound](s.Records[gate].Metadata, kernel.KeyRound)
		if e != nil {
			return e
		}
		beforeReg, registeredBefore, e := kernel.Decode[kernel.RegistrationRecord](s.Records[gate].Metadata, kernel.KeyRegistration)
		if e != nil {
			return e
		}
		interrupted := authorized && publishedBefore[beforeRound.Round] && (!registeredBefore || beforeReg.Round < beforeRound.Round)
		if !interrupted {
			if _, e = kernel.PassExcept(kernel.Rules(), *s, true, gate); e != nil {
				return e
			}
		}
		fresh, e = refreshPanelState(*s)
		if e != nil {
			return e
		}
		s = &fresh
		if e = panelKernelGuard(*s, gate, true); e != nil {
			return e
		}
		g := s.Records[gate]
		if g.Status == "closed" {
			return panelVerbFailure(fmt.Errorf("gate %s is closed", gate))
		}
		count, published, e := kernel.GateRounds(*s, gate)
		if e != nil {
			return e
		}
		next, e := kernel.NextRound(*s, gate)
		if e != nil {
			return e
		}
		round, ok, e := kernel.Decode[kernel.GateRound](g.Metadata, kernel.KeyRound)
		if e != nil {
			return e
		}
		registered, has, e := kernel.Decode[kernel.RegistrationRecord](g.Metadata, kernel.KeyRegistration)
		if e != nil {
			return e
		}
		// A published round without its store receipt is an interrupted create.
		// Validate its files against this request before completing any writes.
		resume := ok && published[round.Round] && (!has || registered.Round < round.Round)
		// The authorized round is new when its number is above every published
		// round. A completion-check fix can skip round numbers, so the number
		// need not be the count plus one.
		n, panels := next, count+1
		if ok && (resume || round.Round >= next) {
			n = round.Round
		}
		if resume {
			panels = count
		}
		if panels > kernel.Allowance(*s, gate) {
			return panelVerbFailure(fmt.Errorf("round %d exceeds the allowance for %s", n, gate))
		}
		if !ok || round.Round != n || (has && registered.Round >= round.Round) {
			return guard.NewFailure(fmt.Sprintf("round %d is not authorized for %s", n, gate), fmt.Sprintf("mindspec next-action %s --apply", shellQuoteTarget(idrender.Spec(s.SpecID))))
		}
		if requested, _ := cmd.Flags().GetInt("round"); cmd.Flags().Changed("round") && requested != round.Round {
			return panelVerbFailure(fmt.Errorf("the authorized round is %d", round.Round))
		}
		panelRoot := workspace.TreeRootForSpecDir(s.SpecDir)
		if panelRoot == "" {
			panelRoot = s.Root
		}
		dir, specDir, e := panelDirFor(panelRoot, s.SpecID, slug, p.Gate)
		if e != nil {
			return e
		}
		reuse, _ := cmd.Flags().GetBool("reuse-orphan-slots")
		var taken, created []string
		if resume {
			for publishedDir, lines := range s.Ledgers {
				for _, line := range lines {
					var event panel.RoundRecord
					if err := json.Unmarshal(line, &event); err != nil {
						return err
					}
					sameItem := event.BeadID == nil && p.BeadID == nil || event.BeadID != nil && p.BeadID != nil && *event.BeadID == *p.BeadID
					if event.Record != panel.RecordRound || event.Round != round.Round || event.Spec != s.SpecID || event.Gate != p.Gate || !sameItem {
						continue
					}
					if filepath.Clean(publishedDir) != filepath.Clean(dir) {
						reuseFlag := ""
						if len(event.OrphanSlots) > 0 {
							reuseFlag = " --reuse-orphan-slots"
						}
						return guard.NewFailure(fmt.Sprintf("round %d is published as panel %s", round.Round, termsafe.Escape(event.Panel)), fmt.Sprintf("mindspec panel create %s --spec %s --gate %s --target %s%s", shellQuoteTarget(event.Panel), shellQuoteTarget(idrender.Spec(s.SpecID)), p.Gate, shellQuoteTarget(expected), reuseFlag))
					}
					taken, created = event.OrphanSlots, event.CreatedSlots
				}
			}
		}

		retry := fmt.Sprintf("mindspec panel create %s --spec %s --gate %s --target %s", shellQuoteTarget(slug), shellQuoteTarget(idrender.Spec(s.SpecID)), p.Gate, shellQuoteTarget(expected))
		if reuse {
			retry += " --reuse-orphan-slots"
		}
		if e = checkKernelPanelSlots(round, taken, created, retry); e != nil {
			return e
		}

		if !resume {
			for _, id := range round.Slots {
				if _, exists := s.Records[id]; !exists {
					created = append(created, id)
				}
			}
		}

		var orphans []string
		orphanMetadata := map[string]map[string]any{}
		for _, id := range s.Steps {
			r := s.Records[id]
			t, _, _ := r.Tuple()
			if slices.Contains(round.Slots, id) && t.Gate == gateBase(*s, gate) && t.Kind == "review-slot" && t.Round == round.Round && ((!resume && r.Status != "closed") || (resume && (slices.Contains(taken, id) || slices.Contains(created, id)))) {
				// Only an unpublished, empty slot can be reused. Stored evidence
				// requires repair by the operator; do not overwrite it.
				for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyPending} {
					if _, exists := r.Metadata[key]; exists {
						return panelVerbFailure(fmt.Errorf("orphan slot %s has stored evidence; restore its panel before use", id))
					}
				}
				if r.Status == "closed" {
					return guard.NewFailure(fmt.Sprintf("slot %s is closed", id), fmt.Sprintf("bd update %s --status open; mindspec panel create %s --spec %s --gate %s --target %s --reuse-orphan-slots", shellQuoteTarget(r.ID), shellQuoteTarget(slug), shellQuoteTarget(idrender.Spec(s.SpecID)), p.Gate, shellQuoteTarget(expected)))
				}
				if !reuse && !slices.Contains(created, id) {
					return guard.NewFailure(fmt.Sprintf("slot %s is open", id), fmt.Sprintf("mindspec panel create %s --spec %s --gate %s --target %s --reuse-orphan-slots", shellQuoteTarget(slug), shellQuoteTarget(idrender.Spec(s.SpecID)), p.Gate, shellQuoteTarget(expected)))
				}

				if slices.Contains(created, id) {
					continue
				}

				lease, _, err := kernel.Decode[kernel.LeaseRecord](r.Metadata, kernel.KeyLease)
				if err != nil {
					return err
				}
				orphanMetadata[id] = map[string]any{kernel.KeySubject: kernel.Subject{Commit: round.Subject}, kernel.KeyLease: kernel.LeaseRecord{Generation: lease.Generation, Ended: "orphan slot reused"}}
				metadata := map[string]any{}
				for key, value := range r.Metadata {
					metadata[key] = value
				}
				for key, value := range orphanMetadata[id] {
					metadata[key] = value
				}
				if _, err := kernel.CheckMetadataSize(id, metadata); err != nil {
					return err
				}
				orphans = append(orphans, id)
			}
		}
		if round.Lens == "" {
			return guard.NewFailure(fmt.Sprintf("lens step %s.r%d.lens must be closed passed before panel create", gateBase(*s, gate), round.Round), fmt.Sprintf("mindspec next-action %s --apply", shellQuoteTarget(idrender.Spec(s.SpecID))))
		}
		if e = kernel.CheckRoundLens(*s, round); e != nil {
			return e
		}
		size := round.SlotCount
		if requested, _ := cmd.Flags().GetInt("reviewers"); cmd.Flags().Changed("reviewers") && requested != size {
			return panelVerbFailure(fmt.Errorf("the authorized round requires %d reviewers", size))
		}
		cfg, e := config.Load(s.Root)
		if e != nil {
			return e
		}
		selected, e := kernel.RoundReviewerSlots(cfg, p.Gate, round)
		if e != nil {
			return e
		}
		roster := make([]panel.RosterSlot, len(selected))
		slots := make([]string, len(selected))
		lenses, e := kernel.RoundLenses(*s, round)
		if e != nil {
			return e
		}
		for i, r := range selected {
			roster[i] = panel.RosterSlot{Slot: r.Slot, Family: r.Family, Model: r.Model, Lens: r.Lens}
			if r.Lens != "adversarial" {
				for _, lens := range lenses {
					if lens.Slot == r.Slot {
						roster[i].Focus = lens.Lens
					}
				}
			}
			slots[i] = r.Slot
		}
		if e = checkPanelSlugOwner(s.Root, slug, s.SpecID, p.Gate, dir); e != nil {
			return e
		}
		digest, e := panelSubjectReader(p.Gate, specDir, lsTreeForPanelFn)(panel.PanelDirScanRoot(dir), round.Subject, panel.Subject(p.Gate, specDir))
		if e != nil {
			return e
		}
		specPath, e := filepath.Rel(panelRoot, filepath.Join(specDir, "spec.md"))
		if e != nil {
			return e
		}
		specData, present, e := fileAtRefForPanelBriefFn(s.Root, round.Subject, filepath.ToSlash(specPath))
		if e != nil {
			return e
		}
		if !present {
			return guard.NewFailure(fmt.Sprintf("reviewed file %s is absent at commit %s", termsafe.Escape(filepath.ToSlash(specPath)), termsafe.Escape(round.Subject)), "add the spec file and commit it, then authorize a new review round")
		}
		if panel.AcceptanceCriteriaSection(string(specData)) == "no acceptance criteria section found" {
			return guard.NewFailure("reviewed file "+termsafe.Escape(filepath.ToSlash(specPath))+" has no Acceptance Criteria section", "add an Acceptance Criteria section and commit it, then authorize a new review round")
		}
		regions, e := resolvePanelBriefRegions(s.Root, specDir, s.SpecID, round.Subject, p.Gate, cfg)
		if e != nil {
			return e
		}
		body, e := kernel.ReviewSlotBody(*s, gate)
		if e != nil {
			return e
		}
		overrides, _ := cmd.Flags().GetStringArray("reviewer")
		in := panel.CreateInput{OrphanSlots: orphans, CreatedSlots: created, Lens: round.Lens, Orchestrated: true, KernelGate: gate, Scope: round.Paths, Spec: s.SpecID, BeadID: p.BeadID, Target: expected, Gate: p.Gate, Round: round.Round, ReviewedHeadSHA: round.Subject, SubjectDigest: digest, Roster: roster, ExpectedReviewers: size, ReviewersOverride: true, ReviewerOverrides: overrides, BriefBody: body, BriefRegions: regions, HasRunner: func(f string) bool { _, ok := cfg.RunnerFor(f); return ok }}
		checkCreate := panel.CheckCreate
		if resume {
			checkCreate = panel.CheckPublishedCreate
		}
		if e = checkCreate(dir, in); e != nil {
			return panelCreateFailure(e, slug, in)
		}
		isolation, e := config.IsolationRootFor(s.Root)
		if e != nil {
			return e
		}
		if e := createIsolationRoot(s.Root, isolation); e != nil {
			return e
		}
		ignored := newExecutor(s.Root).CheckSlotIgnore(s.Root, isolation) == nil
		e = phase.WithPhaseLock(s.Root, func() error {
			// The ledger can select from kernel slots; it cannot authorize slots.
			if err := checkKernelPanelSlots(round, taken, created, retry); err != nil {
				return err
			}
			if err := s.Store.CheckUnchanged(append(append([]string{gate}, orphans...), created...)...); err != nil {
				return guard.NewFailure("panel inputs changed before the write", fmt.Sprintf("mindspec panel create %s --spec %s --gate %s", shellQuoteTarget(slug), shellQuoteTarget(idrender.Spec(s.SpecID)), p.Gate))
			}
			if resume {
				// Recheck after the phase lock and leave published files intact.
				if e = panel.CheckPublishedCreate(dir, in); e != nil {
					return panelCreateFailure(e, slug, in)
				}
			} else {
				release, e := cleanupPriorRound(s.Root, dir, round.Round, ignored)
				if e != nil {
					return e
				}
				defer release()
				if e = panel.Create(dir, in); e != nil {
					return panelCreateFailure(e, slug, in)
				}
			}
			for _, id := range orphans {
				if err := s.Store.WriteMetadata(id, orphanMetadata[id]); err != nil {
					return err
				}
			}
			// New slots and reused leases must exist before the registration
			// receipt. A retry skips these slots because they were not orphans.
			for _, id := range created {
				if _, exists := s.Records[id]; exists {
					continue
				}
				tuple, err := kernelid.Parse(id)
				if err != nil {
					return err
				}
				if _, err := s.Store.Create(kernel.CreateRecord{ID: id, Parent: gate, Type: "step", Title: "review-slot", Tuple: tuple, Metadata: kernel.Metadata(kernel.KeySubject, kernel.Subject{Commit: round.Subject})}); err != nil {
					return err
				}
			}

			directories := []string{}
			for _, path := range kernel.RegisteredPanelPaths(*s, gate) {
				directories = append(directories, strings.TrimSuffix(path, "/"))
			}
			recordRoot := workspace.TreeRootForSpecDir(specDir)
			if recordRoot == "" {
				recordRoot = s.Root
			}
			rel, e := filepath.Rel(recordRoot, dir)
			if e != nil {
				return e
			}
			directories = append(directories, filepath.ToSlash(rel))
			sort.Strings(directories)
			directories = slices.Compact(directories)
			registration := kernel.RegistrationRecord{Slug: slug, Round: round.Round, Subject: round.Subject, Slots: slots, Directories: directories}
			if e = s.Store.WriteMetadata(gate, kernel.Metadata(kernel.KeyRegistration, registration)); e != nil {
				return e
			}
			return nil
		})
		if e != nil {
			return e
		}
		fmt.Fprintf(cmd.OutOrStdout(), "panel %s registered: round %d, %d expected reviewer(s), reviewed_head_sha %s\n", slug, round.Round, size, round.Subject)
		return nil
	}()
}

func checkKernelPanelSlots(round kernel.GateRound, orphans, created []string, retry string) error {
	for _, ids := range [][]string{orphans, created} {
		for _, id := range ids {
			if !slices.Contains(round.Slots, id) {
				return guard.NewFailure(fmt.Sprintf("panel round record lists slot %s outside the authorized round", termsafe.Escape(id)), "restore the panel round record from a valid backup, then run "+retry)
			}
		}
	}
	return nil
}

func withKernelPanelVerb(cmd *cobra.Command, slug string, rebind bool, mutate func() error) error {
	root, reg, err := resolvePanelVerb(cmd, slug)
	if err != nil {
		return mutate()
	}
	if reg.Panel.Gate != "bead" && reg.Panel.Gate != "final_review" {
		return mutate()
	}
	s, err := panelKernelStateFn(root, reg.Panel.Spec)
	if err != nil {
		return err
	}
	if s == nil {
		return mutate()
	}
	return kernel.WithWritePlan(*s, func(prepared kernel.State) error {
		s = &prepared
		fresh, e := refreshPanelState(*s)
		if e != nil {
			return e
		}
		s = &fresh
		gate := kernelPanelGate(*s, reg.Panel)
		if e = panelKernelGuard(*s, gate, false); e != nil {
			return e
		}
		if !rebind {
			if _, e = kernel.PassExcept(kernel.Rules(), *s, true, gate); e != nil {
				return e
			}
		}
		if e = mutate(); e != nil {
			return e
		}
		fresh, e = refreshPanelState(*s)
		if e != nil {
			return e
		}
		if !rebind {
			if cmd.Name() == "defer" {
				finding, _ := cmd.Flags().GetString("finding")
				if finding == "" {
					finding = "slot"
				}
				to, _ := cmd.Flags().GetString("bead")
				slot, _ := cmd.Flags().GetString("slot")
				n, _ := cmd.Flags().GetInt("round")
				res, err := kernel.TallyPanel(fresh, panel.Registration{Dir: reg.Dir})
				if err != nil {
					return panelVerbFailure(err)
				}
				view := kernel.FilterDispositions(fresh, gateBase(fresh, gate), res)
				var selected panel.Deferral
				for _, d := range view.Panel.Deferrals {
					if d.Round == n && d.Slot == slot && d.Finding == finding && d.Bead == to {
						selected = d
					}
				}
				at, err := time.Parse(time.RFC3339Nano, selected.CreatedAt)
				if err != nil {
					return panelVerbFailure(fmt.Errorf("panel deferral has no valid created_at"))
				}
				record := kernel.DeferRecord{Finding: finding, To: to, Reason: "panel defer", At: at, Panel: slug, Round: n, Slot: slot, FindingSHA256: selected.FindingSHA256, SourceVerdict: selected.SourceVerdict, SourceFileSHA256: selected.SourceFileSHA256, VerifyStep: selected.VerifyStep}
				history, has, err := kernel.Decode[[]kernel.DeferRecord](fresh.Records[gate].Metadata, kernel.KeyDeferrals)
				if err != nil {
					return err
				}
				if !has {
					old, ok, err := kernel.Decode[kernel.DeferRecord](fresh.Records[gate].Metadata, kernel.KeyDefer)
					if err != nil {
						return err
					}
					if ok {
						history = append(history, old)
					}
				}
				duplicate := false
				for _, old := range history {
					duplicate = duplicate || (kernel.KeepDisposition(fresh, gateBase(fresh, gate), old.Round, old.VerifyStep, old.At.UTC().Format(time.RFC3339Nano)) && old.Panel == record.Panel && old.Round == record.Round && old.Slot == record.Slot && old.Finding == record.Finding && old.To == record.To && old.FindingSHA256 == record.FindingSHA256 && old.SourceVerdict == record.SourceVerdict && old.SourceFileSHA256 == record.SourceFileSHA256 && old.VerifyStep == record.VerifyStep)
				}
				if !duplicate {
					history = append(history, record)
					if e = fresh.Store.WriteMetadata(gate, map[string]any{kernel.KeyDefer: record, kernel.KeyDeferrals: history}); e != nil {
						return e
					}
				}
			}
			if e = closeRetalliedChildren(fresh, gate, reg.Dir); e != nil {
				return e
			}
			fresh, e = refreshPanelState(fresh)
			if e != nil {
				return e
			}
		}
		_, e = kernel.Pass(kernel.Rules(), fresh, true)
		return e
	})
}

func closeRetalliedChildren(s kernel.State, gate, dir string) error {
	res, err := kernel.TallyPanel(s, panel.Registration{Dir: dir})
	if err != nil {
		return err
	}
	round, ok, err := kernel.Decode[kernel.GateRound](s.Records[gate].Metadata, kernel.KeyRound)
	if err != nil {
		return err
	}
	if res.Panel == nil {
		return panelVerbFailure(fmt.Errorf("panel registration is missing"))
	}
	held, err := kernel.TallyHeldForJudge(s, gate)
	if err != nil {
		return panelVerbFailure(err)
	}
	if held {
		return nil
	}
	filtered := kernel.FilterDispositions(s, gateBase(s, gate), res)
	if !ok || !filtered.PassRule(res.Panel.ReviewedHeadSHA == round.Subject) || kernel.VerifyRetallyFits(s, gate, res) != nil {
		return nil
	}
	// Refuse a foreign child before any close writes.
	var children []string
	for _, r := range s.Records {
		if r.Status == "closed" {
			continue
		}
		t, owned, e := r.Tuple()
		if r.Parent == s.Records[gate].ID && (!owned || e != nil || t.Epic != s.Epic) {
			children = append(children, r.ID)
		}
	}
	if len(children) > 0 {
		sort.Strings(children)
		return panelVerbFailure(fmt.Errorf("foreign-child-open: %s; close or re-parent those children with bd", strings.Join(children, ", ")))
	}
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		if r.Status == "closed" || t.Gate != gateBase(s, gate) || (t.Kind != "fix" && t.Kind != "verify" && !(t.Kind == "decision" && t.Cause == "limit")) {
			continue
		}
		for _, child := range s.Records {
			if child.Parent == r.ID && child.Status != "closed" {
				children = append(children, child.ID)
			}
		}
	}
	if len(children) > 0 {
		sort.Strings(children)
		return panelVerbFailure(fmt.Errorf("open children %s prevent close", strings.Join(children, ", ")))
	}
	for _, id := range s.Steps {
		r := s.Records[id]
		t, _, _ := r.Tuple()
		if r.Status == "closed" || t.Gate != gateBase(s, gate) || (t.Kind != "fix" && t.Kind != "verify" && !(t.Kind == "decision" && t.Cause == "limit")) {
			continue
		}

		if err = kernel.WithCASRetry(func() error {
			current, e := s.Store.Lookup(id)
			if e != nil {
				return e
			}
			if e = s.Store.WriteReceipt(id, kernel.Receipt{Kind: "superseded", Retally: "passing-tally"}); e != nil {
				return e
			}
			if current.Status == "closed" {
				return nil
			}
			return s.Store.SetStatusIf(id, current.Status, "closed")
		}); err != nil {
			return err
		}
	}
	return nil
}

// panelRecords returns the stored slot verdicts of the panel at dir when its
// spec is enrolled. Only a bead or final review gate holds slot records, so
// any other gate gives nil and reads no tracker. A pre-kernel panel gives
// nil, so it reads the disk files only. An enrolled panel with no tracker
// store is refused.
func panelRecords(root, dir string) (map[string][]byte, error) {
	reg := panel.ReadRegistration(dir)
	if !panelHoldsSlotRecords(reg) {
		return nil, nil
	}
	s, err := panelKernelStateFn(root, reg.Panel.Spec)
	return panelStateRecords(reg, s, err)
}

// panelHoldsSlotRecords reports whether reg is a gate whose slot verdicts
// can be kernel records: a bead or final review panel of a spec.
func panelHoldsSlotRecords(reg panel.Registration) bool {
	return reg.Err == nil && reg.Panel.Spec != "" && (reg.Panel.Gate == "bead" || reg.Panel.Gate == "final_review")
}

// panelStateRecords returns the slot records of reg from a kernel state that
// the caller read once. A tracker failure on an orchestrated panel is
// returned, because no disk file substitutes for a record. A tracker failure
// on another panel gives nil, which reads the disk files.
func panelStateRecords(reg panel.Registration, s *kernel.State, err error) (map[string][]byte, error) {
	if err != nil {
		if reg.Panel.Orchestrated {
			return nil, err
		}
		return nil, nil
	}
	return kernel.PanelRecords(s, reg.Dir), nil
}

// panelRecordSource gives panelRecords for each panel directory.
func panelRecordSource(root string) panel.RecordSource {
	return func(dir string) (map[string][]byte, error) { return panelRecords(root, dir) }
}

// panelTally is the tally of every panel verb. It counts the records that
// the kernel tally counts.
func panelTally(root, dir string) (*panel.Result, error) {
	return panel.TallySource(dir, panelRecordSource(root))
}

// panelTallyStatuses tallies dir and reads its slot statuses from one read
// of the slot records, so the rule line and the slot statuses agree.
func panelTallyStatuses(root, dir string) (*panel.Result, []panel.SlotStatus, error) {
	records, err := panelRecords(root, dir)
	if err != nil {
		return nil, nil, err
	}
	res, err := panel.TallyRecords(dir, records)
	if err != nil {
		return nil, nil, err
	}
	statuses, err := panelSlotStatusesRecords(root, res, records)
	return res, statuses, err
}

// panelFindingVerdict reads the counted submission of slot with the records
// of panelTally.
func panelFindingVerdict(root, dir, slot string, round int) (panel.FindingVerdict, error) {
	records, err := panelRecords(root, dir)
	if err != nil {
		return panel.FindingVerdict{}, err
	}
	return panel.ReadSubmittedFindingVerdictRecords(dir, slot, round, records)
}
