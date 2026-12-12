package kernel_test

import (
	"flag"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
)

func TestS135RepairPrintedRun(t *testing.T) {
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
	f, id, deps := actorFixture(t)
	leaseActor(t, f, id, deps)
	changeActorMetadata(t, f, id, "open")
	actorRefusal(t, f, func() error {
		_, err := kernel.Submit(f.State(), kernel.SubmitOptions{Step: id, Repair: true, Reason: "raw close"})
		return err
	}, "repair requires a closed step")
}
