package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

// TestPanelCreate_RoundSkippedByCompletionFix covers a bead whose rounds 1 to
// 4 have panels, whose round 5 completion check failed, and whose fix of round
// 6 moved the subject. The kernel authorizes round 6 on the new head with no
// panel for round 5, so panel create must register round 6.
func TestPanelCreate_RoundSkippedByCompletionFix(t *testing.T) {
	f, gate, head := kernelPanelFixture(t)
	item := f.Items[0]
	for n := 1; n <= 4; n++ {
		kernelPanelAuthorise(f, gate, head, n, 2)
		if n > 1 {
			fix := fmt.Sprintf("%s.r%d.fix", gate, n)
			f.Create(fix, gate)
			kernelPanelClose(t, f, fix, head)
		}
		out, e := kernelPanelCreate(t, f, item, "--bead", item)
		kernelPanelRequire(t, out, e)
		kernelPanelVerdict(t, f, gate, head, item, "R1", "APPROVE", n)
		kernelPanelVerdict(t, f, gate, head, item, "R2", "APPROVE", n)
	}
	// The completion check of round 4 failed. Its fix of round 5 and the fix
	// of round 6 each moved the subject; only the last head is authorized.
	rebindWrite(t, f.Root, "moved.txt", "completion fix")
	actorCmdGit(t, f, "add", "--", "moved.txt")
	actorCmdGit(t, f, "-c", "user.name=Kernel Test", "-c", "user.email=kernel@example.invalid", "commit", "-qm", "completion fix")
	moved := actorCmdGit(t, f, "rev-parse", "HEAD")
	actorCmdGit(t, f, "update-ref", "refs/heads/bead/"+item, moved)
	fix := gate + ".r6.fix"
	f.Create(fix, gate)
	kernelPanelClose(t, f, fix, moved)
	kernelPanelAuthorise(f, gate, moved, 6, 2)

	// A stale request for a round at or below a published round stays refused.
	out, e := kernelPanelCreate(t, f, item, "--bead", item, "--round", "5")
	kernelPanelRefusal(t, out, e, "the authorized round is 6")

	out, e = kernelPanelCreate(t, f, item, "--bead", item)
	kernelPanelRequire(t, out, e)
	if !strings.Contains(out, "round 6") {
		t.Fatalf("panel create did not register round 6: %s", out)
	}
	reg, ok, err := kernel.Decode[kernel.RegistrationRecord](f.Record(gate).Metadata, kernel.KeyRegistration)
	f.Must(err)
	if !ok || reg.Round != 6 || reg.Subject != moved {
		t.Fatalf("registration is not round 6 on the new head: %+v", reg)
	}
	res, err := panel.Tally(filepath.Join(f.SpecDir, "reviews", item))
	f.Must(err)
	if res.Panel == nil || res.Panel.Round != 6 || res.Panel.ReviewedHeadSHA != moved {
		t.Fatalf("panel snapshot is not round 6 on the new head: %+v", res.Panel)
	}

	// The registered round cannot be created again.
	before := kerneltest.Snapshot(t, f)
	out, e = kernelPanelCreate(t, f, item, "--bead", item)
	kernelPanelRefusal(t, out, e, "round 7 ")
	if before != kerneltest.Snapshot(t, f) {
		t.Fatal("duplicate create wrote")
	}

	next, err := kernel.NextAction(f.State(), true)
	f.Must(err)
	slots := map[string]bool{}
	for _, a := range next.Actions {
		slots[a.Step] = true
	}
	for i := 1; i <= 2; i++ {
		if id := fmt.Sprintf("%s.r6.R%d", gate, i); !slots[id] {
			t.Fatalf("next-action does not list slot %s: %+v", id, next.Actions)
		}
	}
	if n, err := kernel.NextRound(f.State(), gate); err != nil || n != 7 {
		t.Fatalf("next round after a skipped round is %d (%v), want 7", n, err)
	}
}
