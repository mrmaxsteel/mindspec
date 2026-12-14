package complete

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/gitutil"
	"github.com/mrmaxsteel/mindspec/internal/guard"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/validate"
)

func TestS135MergeBeforeClose(t *testing.T) {
	f := newWindowFixture(t)
	f.registerLedger()
	closeFn := closeBeadFn
	closeBeadFn = func(ids ...string) error {
		rows, err := namingMerges(f.ex, "spec/"+closingSpec, closingBead)
		if err != nil || len(rows) != 1 {
			t.Fatalf("close ran before merge commit: %v %v", rows, err)
		}
		gates, ok, err := kernel.Decode[CompleteGates](f.meta, completeGatesKey)
		if err != nil || !ok || gates.Content != "PASS" || gates.Review != "PASS" || gates.Tree == "" {
			t.Fatalf("missing pre-merge gates: %+v %v", gates, err)
		}
		return closeFn(ids...)
	}
	r, err := f.run(CompleteOpts{})
	if err != nil || !f.closed || !r.BeadClosed {
		t.Fatalf("completion: %+v %v", r, err)
	}
}
func s135Conflict(t *testing.T, override string) *windowFixture {
	t.Helper()
	f := sourceConflictWindow(t)
	if override != "" {
		f, _ = s133CheckFixture(t, "enforce", "adr")
		writeFile(t, f.specWT, "README.md", "spec changed\n")
		gitRun(t, f.specWT, "commit", "-qam", "spec change")
		if _, err := f.run(CompleteOpts{Check: true}); err == nil || !strings.Contains(err.Error(), "adr-divergence") {
			t.Fatalf("fixture must need override: %v", err)
		}
	}
	f.registerLedger()
	_, err := f.run(CompleteOpts{OverrideADR: override})
	if err == nil || !strings.Contains(err.Error(), "--resolve-merge") {
		t.Fatalf("no conflict recovery: %v", err)
	}
	if strings.Contains(err.Error(), "--merge-only") {
		t.Fatalf("plain completion printed merge-only recovery: %v", err)
	}
	if f.closed || f.closeCalls != 0 || !gitutil.MergeInProgress(f.specWT) {
		t.Fatal("conflict closed the bead or lost merge state")
	}
	gates, ok, err := kernel.Decode[CompleteGates](f.meta, completeGatesKey)
	if err != nil || !ok || gates.Tree == "" {
		t.Fatalf("no durable gate evidence: %+v %v", gates, err)
	}
	return f
}
func TestS135ConflictStaysOpen(t *testing.T) { s135Conflict(t, "") }
func s135Resolve(t *testing.T, f *windowFixture) {
	t.Helper()
	writeFile(t, f.specWT, "README.md", "resolved\n")
	gitRun(t, f.specWT, "add", "README.md")
}
func TestS135ResolveMergeReuse(t *testing.T) {
	f := s135Conflict(t, "intentional divergence")
	if f.meta[kernel.KeyADROverride] != "intentional divergence" {
		t.Fatal("override was not stored before conflict")
	}
	s135Resolve(t, f)
	writeFile(t, f.specWT, "feature.txt", "resolved feature\n")
	gitRun(t, f.specWT, "add", "feature.txt")
	oldScan, oldPreflight := panelScanFn, completeWorkDestructionPreflightFn
	defer func() { panelScanFn, completeWorkDestructionPreflightFn = oldScan, oldPreflight }()
	panelScanFn = func(...string) []panel.Registration { t.Fatal("stored review gate was re-run"); return nil }
	completeWorkDestructionPreflightFn = func(string, string, string, string, string) error {
		t.Fatal("stored preflight gate was re-run")
		return nil
	}
	oldDocs, oldADRs := resolutionDocsFn, resolutionADRsFn
	defer func() { resolutionDocsFn, resolutionADRsFn = oldDocs, oldADRs }()
	called := map[string]int{}
	probe := func(name string, e executor.Executor, base, head string) {
		called[name]++
		paths, err := e.ChangedFiles(base, head)
		if err != nil || !reflect.DeepEqual(paths, []string{"README.md", "feature.txt"}) {
			t.Fatalf("%s got non-resolution paths: %v %v", name, paths, err)
		}
	}
	resolutionDocsFn = func(root, base, head, owner string, e executor.Executor) *validate.Result {
		probe("docs", e, base, head)
		return oldDocs(root, base, head, owner, e)
	}
	resolutionADRsFn = func(root, base string, e executor.Executor, dir, item, head, owner string) (*validate.Result, []validate.DivergenceFinding) {
		probe("adrs", e, base, head)
		return oldADRs(root, base, e, dir, item, head, owner)
	}
	// The stored panel gate must suffice even if a manifest is no longer present.
	// The manifest is outside the resolution scope; no gate should read it here.
	gatesBefore := f.meta[completeGatesKey]
	r, err := f.run(CompleteOpts{ResolveMerge: true})
	if err != nil || r == nil || !r.BeadClosed || !f.closed {
		t.Fatalf("resolve: %+v %v", r, err)
	}
	if called["docs"] != 1 || called["adrs"] != 1 {
		t.Fatalf("resolution gates did not run: %v", called)
	}
	if gatesBefore == nil {
		t.Fatal("no original gates to reuse")
	}
}
func TestS135ResolveMergeIdempotent(t *testing.T) {
	f := s135Conflict(t, "")
	s135Resolve(t, f)
	_, err := f.run(CompleteOpts{ResolveMerge: true})
	if err != nil {
		t.Fatal(err)
	}
	head := gateRevParse(t, f.specWT, "HEAD")
	meta := fmtMetadata(f.meta)
	calls := f.closeCalls
	writes := 0
	writer := completeMergeMetadataFn
	completeMergeMetadataFn = func(id string, updates map[string]any) error { writes++; return writer(id, updates) }
	r, err := f.run(CompleteOpts{ResolveMerge: true})
	if err != nil || r == nil || !r.AlreadyMerged || head != gateRevParse(t, f.specWT, "HEAD") || meta != fmtMetadata(f.meta) || calls != f.closeCalls || writes != 0 {
		t.Fatalf("second resolve changed state: %+v %v", r, err)
	}
}
func fmtMetadata(meta map[string]any) string { data, _ := json.Marshal(meta); return string(data) }
func TestS135ResolveMergeNewDomain(t *testing.T) {
	f := sourceConflictWindow(t)
	writeFile(t, f.specWT, ".mindspec/domains/other/OWNERSHIP.yaml", "paths:\n  - internal/other/**\n")
	writeFile(t, f.specWT, ".mindspec/specs/"+closingSpec+"/plan.md", "---\nstatus: Approved\nadr_citations: []\n---\n")
	gitRun(t, f.specWT, "add", ".mindspec/domains/other/OWNERSHIP.yaml", ".mindspec/specs/"+closingSpec+"/plan.md")
	gitRun(t, f.specWT, "commit", "-qm", "other ownership")
	f.registerLedger()
	_, err := f.run(CompleteOpts{OverrideADR: "intentional existing divergence"})
	if err == nil || f.closed {
		t.Fatal("expected an open conflict")
	}
	s135Resolve(t, f)
	writeFile(t, f.specWT, "internal/other/new.go", "package other\n")
	writeFile(t, f.specWT, ".mindspec/domains/other/architecture.md", "Other domain docs.\n")
	gitRun(t, f.specWT, "add", "internal/other/new.go", ".mindspec/domains/other/architecture.md")
	_, err = f.run(CompleteOpts{ResolveMerge: true})
	if err == nil || !strings.Contains(err.Error(), "internal/other/new.go") || f.closed {
		t.Fatalf("new domain path did not block: %v", err)
	}
	wantRecovery := "add the owning domain to ## Impacted Domains, then retry mindspec complete " + closingBead + " --resolve-merge --override-adr 'intentional existing divergence'"
	if !strings.HasSuffix(err.Error(), "\nrecovery: "+wantRecovery) || guard.IsFloorMatch(wantRecovery) {
		t.Fatalf("wrong resolution recovery: %v", err)
	}
}
func TestS135KernelGateNoManifest(t *testing.T) {
	saveAndRestore(t)
	f, gate, head := completeKernelFixture(t)
	oldStatus := gateStatusFn
	gateStatusFn = func(string) (string, error) { return "", nil }
	defer func() { gateStatusFn = oldStatus }()
	rawLandCompletion(t, f)
	installCompleteKernelRun(t, f)
	s := f.State()
	if kernel.CheckPassedGate(s, gate) != nil {
		t.Fatal("fixture kernel gate did not pass")
	}
	if len(s.Panels) != 1 || panel.CheckCore3(s.Panels[0]) == nil {
		t.Fatal("negative control needs a missing manifest")
	}
	cfg, err := config.Load(f.Root)
	f.Must(err)
	cfg.Enforcement.PanelGate = true
	// Content is already covered by the kernel; real legacy coverage would refuse.
	ex := &executor.MockExecutor{RevParseRefResult: head}
	raw, err := f.Command("git", "rev-list", "--parents", "-n", "1", "HEAD")
	f.Must(err)
	parts := strings.Fields(string(raw))
	row := executor.MergeIdentity{SHA: parts[0], Parents: parts[1:]}
	_, err = runMergedCompletion(f.Root, f.Items[0], f.SpecID, f.Epic, "bead/"+f.Items[0], f.Root, row, ex, CompleteOpts{kernelState: &s}, false, nil)
	f.Must(err)
	if f.State().Records[f.Items[0]].Status != "closed" {
		t.Fatal("kernel evidence did not close bead")
	}
}

func TestS135ResolveMergeFinalWriteRetry(t *testing.T) {
	f := s135Conflict(t, "")
	s135Resolve(t, f)
	write := completeMergeMetadataFn
	failed := false
	completeMergeMetadataFn = func(id string, updates map[string]any) error {
		if gates, ok := updates[completeGatesKey].(CompleteGates); ok && gates.Finalized && !failed {
			failed = true
			return errors.New("final record unavailable")
		}
		return write(id, updates)
	}
	r, err := f.run(CompleteOpts{ResolveMerge: true})
	if err == nil || !failed || r == nil || !f.closed {
		t.Fatalf("fault did not reach final write: %+v %v", r, err)
	}
	if _, err := f.ex.RevParseRef(f.root, "bead/"+closingBead); err == nil {
		t.Fatal("fixture must have finished branch cleanup")
	}
	_, err = f.run(CompleteOpts{ResolveMerge: true})
	if err != nil {
		t.Fatal(err)
	}
}

func TestS135ResolveMergeLateCommit(t *testing.T) {
	f := s135Conflict(t, "")
	s135Resolve(t, f)
	closeFn := closeBeadFn
	closeBeadFn = func(...string) error { return errors.New("close unavailable") }
	if _, err := f.run(CompleteOpts{ResolveMerge: true}); err == nil || f.closed {
		t.Fatalf("expected failed close: %v", err)
	}
	closeBeadFn = closeFn
	writeFile(t, f.beadWT, "late.txt", "late work\n")
	gitRun(t, f.beadWT, "add", "late.txt")
	gitRun(t, f.beadWT, "commit", "-qm", "late work")
	head, meta, writes := gateRevParse(t, f.specWT, "HEAD"), fmtMetadata(f.meta), 0
	writer := completeMergeMetadataFn
	completeMergeMetadataFn = func(id string, updates map[string]any) error { writes++; return writer(id, updates) }
	_, err := f.run(CompleteOpts{ResolveMerge: true})
	if err == nil || !strings.Contains(err.Error(), "land the extra commits on the spec branch") || f.closed || f.closeCalls != 0 || writes != 0 || meta != fmtMetadata(f.meta) || head != gateRevParse(t, f.specWT, "HEAD") {
		t.Fatalf("unlanded tip was not refused before mutation: closed=%v writes=%d err=%v", f.closed, writes, err)
	}
	// Apply the recovery. A separate merge lands the new tip without a second naming merge.
	gitRun(t, f.specWT, "merge", "--no-ff", "-m", "land extra work", "bead/"+closingBead)
	if _, err := f.run(CompleteOpts{ResolveMerge: true}); err != nil || !f.closed {
		t.Fatalf("recovery did not converge: %v", err)
	}
}

func TestS135OverrideStoredReason(t *testing.T) {
	f, _ := s133CheckFixture(t, "enforce", "adr")
	f.meta[kernel.KeyADROverride] = "stored reason"
	f.registerLedger()
	head, meta, writes := gateRevParse(t, f.specWT, "HEAD"), fmtMetadata(f.meta), 0
	writer := completeMergeMetadataFn
	completeMergeMetadataFn = func(id string, updates map[string]any) error { writes++; return writer(id, updates) }
	_, err := f.run(CompleteOpts{OverrideADR: "different reason"})
	if err == nil || !strings.Contains(err.Error(), "already has an override reason") || writes != 0 || f.closed || meta != fmtMetadata(f.meta) || head != gateRevParse(t, f.specWT, "HEAD") {
		t.Fatalf("changed override was not refused before mutation: writes=%d err=%v", writes, err)
	}
	if _, err := f.run(CompleteOpts{OverrideADR: "stored reason"}); err != nil || !f.closed {
		t.Fatalf("equal override failed: %v", err)
	}
}

func TestS135ResolveMergeAfterPlainClose(t *testing.T) {
	f := s135Conflict(t, "")
	s135Resolve(t, f)
	gitRun(t, f.specWT, "commit", "-qm", "Merge bead/"+closingBead+" into spec/"+closingSpec+" ("+closingBead+")")
	r, err := f.run(CompleteOpts{})
	if err != nil || r == nil || !f.closed {
		t.Fatalf("plain completion failed: %+v %v", r, err)
	}
	head, meta, calls, writes := gateRevParse(t, f.specWT, "HEAD"), fmtMetadata(f.meta), f.closeCalls, 0
	writer := completeMergeMetadataFn
	completeMergeMetadataFn = func(id string, updates map[string]any) error { writes++; return writer(id, updates) }
	children := completeFetchChildrenFn
	defer func() { completeFetchChildrenFn = children }()
	completeFetchChildrenFn = func(string) ([]phase.ChildInfo, error) {
		t.Fatal("second completion tried to advance mode")
		return nil, nil
	}
	r, err = f.run(CompleteOpts{ResolveMerge: true})
	if err != nil || r == nil || !r.AlreadyMerged || r.NextMode != "" || writes != 0 || meta != fmtMetadata(f.meta) || calls != f.closeCalls || head != gateRevParse(t, f.specWT, "HEAD") {
		t.Fatalf("second completion changed state or mode: %+v writes=%d err=%v", r, writes, err)
	}
}
