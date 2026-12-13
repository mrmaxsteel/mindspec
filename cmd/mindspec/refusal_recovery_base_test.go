package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/approve"
	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/validate"
)

// New kernel rows share a git repository and a valid base per actor kind.
// Each row restores the raw tracker records before it adds its refusal shape.
// A row that changes files uses its own repository.
type refusalRecoveryBase struct {
	fixture *kerneltest.Fixture
	records []byte
	args    []string
	files   map[string][]byte
}

var refusalRecoveryParent *testing.T
var refusalRecoveryBases map[string]refusalRecoveryBase

func sharedRefusalBase(t *testing.T, group string, build func(*testing.T) (*kerneltest.Fixture, []string)) (*kerneltest.Fixture, []string) {
	t.Helper()
	base, ok := refusalRecoveryBases[group]
	if !ok {
		f, args := build(refusalRecoveryParent)
		refusalReadyWork(f)
		data, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		files := map[string][]byte{}
		err = filepath.WalkDir(filepath.Join(f.SpecDir, "reviews"), func(path string, entry fs.DirEntry, walkErr error) error {
			if os.IsNotExist(walkErr) {
				return nil
			}
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			bytes, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[path] = bytes
			return nil
		})
		f.Must(err)
		base = refusalRecoveryBase{fixture: f, records: data, args: args, files: files}
		refusalRecoveryBases[group] = base
	}
	f := base.fixture
	// Restore panel bytes only between rows. A row's refusal, recovery and
	// replay share their real ledger and files without restoration.
	for path, data := range base.files {
		f.Must(os.WriteFile(path, data, 0600))
	}
	f.Fake.Records = map[string]kernel.Record{}
	f.Must(json.Unmarshal(base.records, &f.Fake.Records))
	f.Fake.Hook = nil
	f.Fake.FailWrite = 0
	f.Store = kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
	f.Store.Spec = f.SpecID
	f.Store.NativeIDs = false
	withTestChdir(t, f.Root)
	s135Runner(t, f)
	t.Cleanup(phase.SetListJSONForTest(func(args ...string) ([]byte, error) { return f.Fake.Run(phaseListArgs(args)...) }))
	t.Cleanup(phase.SetRunBDForTest(f.Fake.Run))
	oldExecutor := newExecutorFn
	newExecutorFn = func(string) executor.Executor {
		return &executor.MockExecutor{DispatchBeadResult: executor.WorkspaceInfo{Path: f.Root}}
	}
	t.Cleanup(func() { newExecutorFn = oldExecutor })
	oldPanel := panelKernelStateFn
	panelKernelStateFn = func(string, string) (*kernel.State, error) { s := f.State(); return &s, nil }
	t.Cleanup(func() { panelKernelStateFn = oldPanel })
	return f, append([]string(nil), base.args...)
}

func refusalReadyWork(f *kerneltest.Fixture) {
	links, _, err := kernel.Decode[kernel.Links](f.Fake.Records[f.Epic].Metadata, kernel.KeyLinks)
	f.Must(err)
	for i := range links {
		if links[i].ID == f.Items[1] {
			links[i].Upstream = nil
		}
	}
	f.Must(f.Store.WriteMetadata(f.Epic, kernel.Metadata(kernel.KeyLinks, links)))
	r := f.Fake.Records[f.Items[1]]
	r.Dependencies = nil
	f.Fake.Records[r.ID] = r
}

// Each exception names the state that requires a non-zero command exit and
// pins both its exit code and diagnostic. Unrelated errors still fail the row.
func expectRecoveryExit(t *testing.T, reason string, code int, message string, err error) error {
	t.Helper()
	exit := otelExitCode(err)
	var process interface{ ExitCode() int }
	if errors.As(err, &process) {
		exit = process.ExitCode()
	}
	if reason == "" || err == nil || exit != code || !strings.Contains(err.Error(), message) {
		return fmt.Errorf("expected recovery exit %d (%s): %v", code, reason, err)
	}
	t.Logf("Expected recovery refusal: %s", reason)
	return nil
}

// Approval rows start with a valid unapproved document and no epic. The CLI
// uses its real validation and tracker writes with the standard executor seam.
func refusalDraftSpec(t *testing.T, f *kerneltest.Fixture) {
	t.Helper()
	rebindWrite(t, f.Root, ".mindspec/config.yaml", "enforcement:\n  panel_gate: false\n")
	rebindWrite(t, f.Root, ".mindspec/domains/core/overview.md", "# Core\nFixture work.\n")
	rebindWrite(t, f.Root, ".mindspec/specs/"+f.SpecID+"/spec.md", `---
status: Draft
---
# Fixture
## Goal
Check recovery through approval.
## Impacted Domains
- **core**: fixture work
## ADR Touchpoints
None.
## Requirements
1. Approve the document.
2. Create its epic.
## Scope
### In Scope
Approval recovery.
### Out of Scope
Implementation.
## Acceptance Criteria
- [ ] Approval exits zero.
- [ ] The epic exists.
- [ ] The spec is approved.
## Open Questions
None.
`)
	if result := validate.ValidateSpec(f.Root, f.SpecID); result.HasFailures() {
		t.Fatal(result.FormatText())
	}
	old := newExecutorFn
	mock := &executor.MockExecutor{MergeBaseResult: actorCmdGit(t, f, "rev-parse", "HEAD")}
	newExecutorFn = func(string) executor.Executor { return mock }
	t.Cleanup(func() { newExecutorFn = old })
	t.Cleanup(approve.SetSpecRunBDForTest(f.Fake.Run))
	merge := func(id string, updates map[string]interface{}) error {
		store := kernel.NewStore(f.Root, id, f.Fake.Run)
		store.Spec = f.SpecID
		return store.WriteMetadata(id, updates)
	}
	t.Cleanup(approve.SetSpecMergeMetadataForTest(merge))
	t.Cleanup(approve.SetLifecycleMergeMetadataForTest(merge))
	actorCmdStore(t, f)
}

func runDraftApprovalRecovery(t *testing.T, f *kerneltest.Fixture, line string) error {
	t.Helper()
	command, _, ok := strings.Cut(line, " for an unapproved spec;")
	if !ok || !strings.HasPrefix(command, "mindspec spec approve ") {
		return fmt.Errorf("wrong approval recovery: %s", line)
	}
	if err := runRefusalRecovery(t, f, command); err != nil {
		return err
	}
	found := false
	for _, r := range f.Fake.Records {
		if r.Type == "epic" && r.Metadata["spec_id"] == f.SpecID {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("approval did not create the spec epic")
	}
	data, err := os.ReadFile(f.SpecDir + "/spec.md")
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), "status: Approved") {
		return fmt.Errorf("approval did not approve the spec")
	}
	return nil
}

// Read current records for a replay while retaining deliberately invalid
// request inputs. A recovery must correct those inputs explicitly.
func refreshRefusalState(f *kerneltest.Fixture, previous kernel.State) kernel.State {
	fresh := f.State()
	if previous.Store == nil {
		fresh.Store = nil
	}
	if previous.Epic != f.Epic {
		fresh.Epic = previous.Epic
	}
	return fresh
}

// Execute the corrected command and keep its options in the caller for replay.
func executeRefusalSubmit(t *testing.T, f *kerneltest.Fixture, o kernel.SubmitOptions) error {
	t.Helper()
	if o.Payload != nil || o.Target != nil || o.BeforeClose != nil {
		_, err := kernel.Submit(f.State(), o)
		return err
	}
	args := []string{o.Step}
	for _, flag := range []struct{ name, value string }{{"--token", o.Token}, {"--record", o.Record}, {"--artifact", o.Artifact}, {"--commit", o.Commit}, {"--answer", o.Answer}, {"--reason", o.Reason}, {"--lease", o.Lease}} {
		if flag.value != "" {
			args = append(args, flag.name, flag.value)
		}
	}
	if o.Repair {
		args = append(args, "--repair")
	}
	return executeRecovery(t, submitCmd, args...)
}

// Permanent rows pin the supported continuation. This also rejects an exit-zero
// inspection even though replay must retain the historical refusal.
func permanentRefusalRecovery(t *testing.T, f *kerneltest.Fixture, line, continuation string, steps ...string) error {
	t.Helper()
	if line != continuation {
		return fmt.Errorf("wrong continuation for a permanent refusal: %s", line)
	}
	evidence := func() []byte {
		state := f.State()
		records := map[string]map[string]any{}
		for _, step := range steps {
			r, exists := state.Records[step]
			if !exists {
				t.Fatalf("historical step disappeared: %s", step)
			}
			records[step] = map[string]any{}
			for _, key := range []string{kernel.KeyRecord, kernel.KeyClose, kernel.KeyClosing, kernel.KeyAnswer, kernel.KeySubject} {
				records[step][key] = r.Metadata[key]
			}
		}
		return refusalJSON(t, records)
	}
	before := string(evidence())
	if err := runRefusalRecovery(t, f, line); err != nil {
		return err
	}
	if string(evidence()) != before {
		return fmt.Errorf("continuation changed historical evidence")
	}
	return nil
}

// Follow the new-grant recovery and retain its token for the replay.
func renewRefusalSubmission(t *testing.T, f *kerneltest.Fixture, line string, o *kernel.SubmitOptions) error {
	t.Helper()
	const command = "mindspec lease <step> --take --reason 'Replace the pending submission'; submit the same evidence with the new submission token"
	if line != command {
		return runRefusalRecovery(t, f, line)
	}
	out, err := invokeRefusalCommand(t, leaseCmd, o.Step, "--take", "--reason", "Replace the pending submission")
	if err != nil {
		return err
	}
	tokens := strings.Fields(out)
	if len(tokens) != 4 {
		return fmt.Errorf("lease did not issue both tokens")
	}
	o.Token = tokens[3]
	return executeRefusalSubmit(t, f, *o)
}
