package main

import (
	"encoding/json"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

// New kernel rows share a git repository and a valid base per actor kind.
// Each row restores the raw tracker records before it adds its refusal shape.
// No recovery in these groups changes refs or tracked files.
type refusalRecoveryBase struct {
	fixture *kerneltest.Fixture
	records []byte
	args    []string
}

var refusalRecoveryParent *testing.T
var refusalRecoveryBases map[string]refusalRecoveryBase

func sharedRefusalBase(t *testing.T, group string, build func(*testing.T) (*kerneltest.Fixture, []string)) (*kerneltest.Fixture, []string) {
	t.Helper()
	base, ok := refusalRecoveryBases[group]
	if !ok {
		f, args := build(refusalRecoveryParent)
		data, err := json.Marshal(f.Fake.Records)
		f.Must(err)
		base = refusalRecoveryBase{f, data, args}
		refusalRecoveryBases[group] = base
	}
	f := base.fixture
	f.Fake.Records = map[string]kernel.Record{}
	f.Must(json.Unmarshal(base.records, &f.Fake.Records))
	f.Fake.Hook = nil
	f.Fake.FailWrite = 0
	f.Store = kernel.NewStore(f.Root, f.Epic, f.Fake.Run)
	f.Store.Spec = f.SpecID
	f.Store.NativeIDs = false
	withTestChdir(t, f.Root)
	s135Runner(t, f)
	oldPanel := panelKernelStateFn
	panelKernelStateFn = func(string, string) (*kernel.State, error) { s := f.State(); return &s, nil }
	t.Cleanup(func() { panelKernelStateFn = oldPanel })
	return f, append([]string(nil), base.args...)
}
