package kernel_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

func TestS135RepairPrintedRun(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, kind := range []string{"implement", "review-slot"} {
		t.Run(kind, func(t *testing.T) {
			f, id, deps := actorFixture(t)
			lease := leaseActor(t, f, id, deps)
			if kind == "review-slot" {
				var subject string
				f, id, lease, subject = slotFixture(t)
				path, err := kernel.SlotVerdictPath(f.State(), id)
				f.Must(err)
				put(t, filepath.Join(f.Root, path), verdictBytes(subject, "R1"))
			} else {
				actorCommit(t, f, "code.txt", "implementation", "bead/"+f.Items[0])
			}
			put(t, filepath.Join(f.Root, ".beads/config.yaml"), "types.custom: gate,step\n")
			changeActorMetadata(t, f, id, "closed")
			kerneltest.SetClock(t, lease.Lease.Expires.Add(time.Second))
			useDefaultRules(t)
			out := reduce(t, f, false)
			for _, run := range out.Run {
				argv := run.Argv
				if len(argv) < 3 || argv[1] != "submit" || argv[2] != id {
					continue
				}
				o := kernel.SubmitOptions{Step: argv[2]}
				flags := flag.NewFlagSet("submit", flag.ContinueOnError)
				flags.BoolVar(&o.Repair, "repair", false, "")
				flags.StringVar(&o.Reason, "reason", "", "")
				flags.StringVar(&o.Commit, "commit", "", "")
				flags.StringVar(&o.Artifact, "artifact", "", "")
				f.Must(flags.Parse(argv[3:]))
				if _, err := kernel.Submit(f.State(), o); err != nil {
					t.Fatalf("printed repair argv %q refused: %v", argv, err)
				}
				if receipt := actorReceipt(t, f, id); !receipt.Repaired || receipt.Via != "repair" {
					t.Fatalf("missing repair receipt: %+v", receipt)
				}
				return
			}
			t.Fatalf("no repair run: %+v", out.Run)
		})
	}
}

func TestS135RepairOpenRefused(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	f, id, deps := actorFixture(t)
	leaseActor(t, f, id, deps)
	changeActorMetadata(t, f, id, "open")
	actorRefusal(t, f, func() error {
		_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Repair: true, Reason: "raw close"})
		return err
	}, "repair requires a closed step")
}

func TestS135RepairDispatchBinding(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	for _, row := range []string{"attempt-999", "attempt-2", "no-dispatch", "other-step", "latest", "new-lease"} {
		t.Run(row, func(t *testing.T) {
			f, id, _, subject := slotFixture(t)
			slot := "R1"
			if row == "no-dispatch" {
				id, slot = strings.Replace(id, "R1", "R2", 1), "R2"
				_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
				f.Must(err)
			}
			path, err := kernel.SlotVerdictPath(f.State(), id)
			f.Must(err)
			dir := filepath.Dir(filepath.Join(f.Root, path))
			if row == "other-step" {
				paneltest.Dispatch(t, dir, slot, id+".a2", 1)
			}
			if row == "new-lease" {
				_, err := kernel.Lease(f.State(), kernel.LeaseOptions{Step: id, Take: true, Reason: "replace"}, kernel.LeaseDeps{})
				f.Must(err)
			}
			file := attemptVerdict(t, f, slot, verdictBytes(subject, slot))
			if strings.HasPrefix(row, "attempt-") {
				file = filepath.Join(filepath.Dir(filepath.Dir(file)), row, "verdict.json")
				put(t, file, verdictBytes(subject, slot))
			}
			changeActorMetadata(t, f, id, "closed")
			before := readFixtureFile(t, filepath.Join(dir, "dispositions.jsonl"))
			submit := func() error {
				_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Repair: true, Reason: "raw close", Artifact: file})
				return err
			}
			if row == "latest" || row == "new-lease" {
				f.Must(submit())
				latest, err := panel.LatestSubmissions(dir, 1)
				f.Must(err)
				if latest[slot].Attempt != 1 || !actorReceipt(t, f, id).Repaired {
					t.Fatal("repair did not publish the dispatched attempt")
				}
				return
			}
			actorRefusal(t, f, submit, "submission token is invalid or the attempt is no longer current")
			if readFixtureFile(t, filepath.Join(dir, "dispositions.jsonl")) != before {
				t.Fatal("refusal changed the ledger")
			}
			if _, err := os.Stat(filepath.Join(f.Root, path)); !os.IsNotExist(err) {
				t.Fatal("refusal published a verdict")
			}
		})
	}
}
