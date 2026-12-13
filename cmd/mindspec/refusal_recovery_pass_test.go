package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func rejectedRoundRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/reject.go:refusedRound:1", "internal error: a complete refused round has no findings", func(t *testing.T) refusalRecoveryFixture {
		f, args := sharedRefusalBase(t, "verify-refused", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "verify") })
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
		f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyFindings, []kernel.Finding{})))
		f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyClosing, kernel.Closing{At: kernel.Now(), Conflict: &kernel.ClosingIdentity{Generation: 2}})))
		state := f.State()
		return refusalRecoveryFixture{f, func() error { _, err := kernel.NextAction(state, false); return err }, func(line string) error {
			line, _, _ = strings.Cut(line, ";")
			return runRefusalRecovery(t, f, line)
		}}
	}}
}

func passRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/pass.go:applyWrite:1", "panel close write is absent", func(t *testing.T) refusalRecoveryFixture {
		f, args := sharedRefusalBase(t, "lens", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "lens") })
		data, err := os.ReadFile(args[4])
		f.Must(err)
		o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
		identity := struct {
			Step, Lease, Record, Commit, Answer, Reason string
			RecordFile, ArtifactFile                    bool
			Repair                                      bool
		}{o.Step, "sha256:" + refusalDigest([]byte(o.Token)), refusalDigest(data), "", "", "", true, false, false}
		pending := map[string]any{"identity": refusalDigest(refusalJSON(t, identity)), "primary": o.Step, "generation": 1, "writes": []any{
			map[string]any{"kind": "panel"},
			map[string]any{"key": o.Step, "kind": "metadata", "receipt": true, "metadata": kernel.Metadata(kernel.KeyClose, kernel.Receipt{Kind: "passed"})},
		}}
		f.Must(f.Store.WriteMetadata(o.Step, kernel.Metadata(kernel.KeyPending, pending)))
		state := f.State()
		return refusalRecoveryFixture{f, func() error { _, err := kernel.Submit(state, o); return err }, func(line string) error { return runRefusalRecovery(t, f, line) }}
	}}
}

func refusalDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
