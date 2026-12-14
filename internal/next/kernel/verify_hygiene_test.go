package kernel_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestVerifyAbsoluteEvidenceHygiene(t *testing.T) {
	if kernel.SerialKernelTest(t) {
		return
	}

	// Force a forbidden token into the root on every host.
	tmp := filepath.Join(t.TempDir(), "tmp")
	if err := os.MkdirAll(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	for _, route := range []string{"record", "payload", "unsafe-reason"} {
		t.Run(route, func(t *testing.T) {
			f := reducerFixture(t)
			if !strings.Contains(filepath.ToSlash(f.Root), "/tmp/") {
				t.Fatal("fixture root must contain a forbidden path token")
			}
			gate := f.Items[0] + ".review"
			refusedPanel(t, f, gate, "review", 1, panel.VerdictRequestChanges)
			reduce(t, f, true)
			id, v := verifyRecord(t, f, gate, 0)
			for i := range v.Returns {
				v.Returns[i].Evidence = filepath.Join(f.SpecDir, "spec.md")
			}
			if route == "unsafe-reason" {
				v.Returns[0].Reason = "see /tmp/private/proof"
			}
			lease, err := testLease(t, f, kernel.LeaseOptions{Step: id}, kernel.LeaseDeps{})
			f.Must(err)
			data, err := json.Marshal(v)
			f.Must(err)
			opts := kernel.SubmitOptions{Step: id, Token: lease.SubmissionToken, Payload: data}
			if route == "record" {
				opts.Payload, opts.Record = nil, recordFile(t, string(data))
			}
			before := kerneltest.Snapshot(t, f)
			_, err = kernel.Submit(f.State(), opts)
			if route == "unsafe-reason" {
				if err == nil || !strings.Contains(err.Error(), "$.returns[0].reason") {
					t.Fatalf("unsafe reason must fail hygiene: %v", err)
				}
				if kerneltest.Snapshot(t, f) != before {
					t.Fatal("refused submission changed the store")
				}
				return
			}
			f.Must(err)
			stored, has, err := kernel.Decode[string](record(t, f, id).Metadata, kernel.KeyRecord)
			f.Must(err)
			if !has || stored != string(data) {
				t.Fatal("hygiene check changed the submitted record")
			}
			lines, err := panel.ReadLedger(filepath.Join(f.SpecDir, "reviews", "review"))
			f.Must(err)
			rows := 0
			for _, line := range lines {
				f.Must(panel.HygienePredicate(line))
				var row panel.DispositionRow
				f.Must(json.Unmarshal(line, &row))
				if row.Record == panel.RecordDisposition {
					rows++
					if row.EvidenceRef != ".mindspec/specs/001-x/spec.md" {
						t.Fatalf("evidence must be relative: %q", row.EvidenceRef)
					}
				}
			}
			if rows != len(v.Returns) {
				t.Fatalf("want %d disposition rows, got %d", len(v.Returns), rows)
			}
		})
	}
}
