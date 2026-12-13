package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func submitChangedRecoveryRow() refusalRecoveryRow {
	return refusalRecoveryRow{"internal/next/kernel/submit.go:Submit:1", "panel changed during submission", func(t *testing.T) refusalRecoveryFixture {
		f, args := sharedRefusalBase(t, "lens", func(t *testing.T) (*kerneltest.Fixture, []string) { return s135SubmitCase(t, "lens") })
		state := f.State()
		faults := 0
		f.Fake.Hook = func(args []string) error {
			if len(args) > 3 && args[0] == "list" && args[1] == "--label" && faults < 16 {
				faults++
				return panel.ErrSubmissionChanged
			}
			return nil
		}
		o := kernel.SubmitOptions{Step: args[0], Token: args[2], Record: args[4]}
		retrying := false
		return refusalRecoveryFixture{fixture: f, refuse: func() error {
			if retrying {
				state = refreshRefusalState(f, state)
			}
			retrying = true
			_, err := kernel.Submit(state, o)
			return err
		}, recover: func(line string) error {
			if line != "submit the same result again" || faults != 16 {
				t.Fatalf("wrong retry or attempt count: %q, %d", line, faults)
			}
			_, err := kernel.Submit(f.State(), o)
			if err != nil {
				t.Fatalf("cleared-fault submit retry failed: %v", err)
			}
			return err
		}}
	}}
}

// Artifact-only inputs must be refused before artifact resolution for both a
// normal submission and a durable-evidence repair. These are the five former
// file-resolution refusal shapes, reached through the public Submit route.
func TestS135SubmitArtifactOnlyInput(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, repair := range []bool{false, true} {
		for _, shape := range []string{"regular", "foreign", "outside", "uncommitted", "changed"} {
			t.Run(fmt.Sprintf("%t/%s", repair, shape), func(t *testing.T) {
				f, args := s135SubmitCase(t, "implement")
				path := filepath.Join(f.Root, "proof.txt")
				switch shape {
				case "regular":
					path = f.Root
				case "foreign":
					dir := t.TempDir()
					actorCmdGit(t, f, "init", "-q", dir)
					path = filepath.Join(dir, "proof")
					f.Must(os.WriteFile(path, []byte("foreign"), 0600))
				case "outside":
					path = f.Root + "/../outside.txt"
					f.Must(os.WriteFile(filepath.Join(filepath.Dir(f.Root), "outside.txt"), []byte("outside"), 0600))
				case "uncommitted":
					path = filepath.Join(f.Root, "uncommitted.txt")
					f.Must(os.WriteFile(path, []byte("new"), 0600))
				case "changed":
					f.Must(os.WriteFile(path, []byte("different"), 0600))
				}
				if repair {
					closeUnreceiptedActor(t, f, args[0])
				}
				state := f.State()
				before := kerneltest.Snapshot(t, f)
				_, err := kernel.Submit(state, kernel.SubmitOptions{Step: args[0], Token: args[2], Artifact: path, Repair: repair, Reason: func() string {
					if repair {
						return "Restore the result"
					}
					return ""
				}()})
				if err == nil || !strings.Contains(err.Error(), "artifact does not fit the step kind") {
					t.Fatalf("artifact resolution reached for %s: %v", shape, err)
				}
				if kerneltest.Snapshot(t, f) != before {
					t.Fatal("artifact-only refusal wrote state")
				}
			})
		}
	}
}

func TestS135SubmitSlotReplacesPriorRecord(t *testing.T) {
	f, args := s135SubmitCase(t, "review-slot")
	f.Must(f.Store.WriteMetadata(args[0], kernel.Metadata(kernel.KeyRecord, "different prior bytes")))
	_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: args[0], Token: args[2], Artifact: args[4]})
	f.Must(err)
	r := f.State().Records[args[0]]
	record, _, err := kernel.Decode[string](r.Metadata, kernel.KeyRecord)
	f.Must(err)
	receipt, _, err := kernel.Decode[kernel.Receipt](r.Metadata, kernel.KeyClose)
	f.Must(err)
	if record == "different prior bytes" || r.Status != "closed" {
		t.Fatalf("slot did not replace the prior record: %+v", r)
	}
	f.Must(kernel.ValidReceipt(f.Root, receipt, r.Metadata))
}

func TestS135ArtifactChecksStayRegistered(t *testing.T) {
	for _, kind := range []string{"implement", "fix", "review-slot", "lens", "verify", "change-judge"} {
		err := kernel.RegisterArtifactCheck(kind, func(kernel.State, kernel.Record, kernel.Receipt) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "duplicate artifact check") {
			t.Fatalf("public registration changed %s: %v", kind, err)
		}
	}
}
