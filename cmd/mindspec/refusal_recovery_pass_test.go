package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func rejectedRoundRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/reject.go:refusedRound:1", "internal error: a complete refused round has no findings", func(t *testing.T) refusalRecoveryFixture {
		f, args := sharedRefusalBase(t, "verify-refused", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "verify") })
		actorCmdGit(t, f, "symbolic-ref", "HEAD", "refs/heads/spec/"+f.SpecID)
		original := f.State().Records[args[0]]
		f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyFindings, []kernel.Finding{})))
		f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyClosing, kernel.Closing{At: kernel.Now(), Conflict: &kernel.ClosingIdentity{Generation: 2}})))
		state := f.State()
		retrying := false
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			if retrying {
				state = refreshRefusalState(f, state)
			}
			retrying = true
			_, err := kernel.NextAction(state, false)
			return err
		}, recover: func(line string) error {
			want := "restore the findings in the closing record for '" + args[0] + "'; no command can recover lost findings"
			if line != want {
				return fmt.Errorf("wrong findings recovery: %s", line)
			}
			f.Must(f.Store.WriteMetadata(args[0], map[string]any{kernel.KeyFindings: original.Metadata[kernel.KeyFindings], kernel.KeyClosing: original.Metadata[kernel.KeyClosing]}))
			_, err := kernel.NextAction(f.State(), false)
			return err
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
		retrying := false
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			if retrying {
				state = refreshRefusalState(f, state)
			}
			retrying = true
			_, err := kernel.Submit(state, o)
			return err
		}, recover: func(line string) error { return renewRefusalSubmission(t, f, line, &o) }}
	}}
}

func refusalDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
