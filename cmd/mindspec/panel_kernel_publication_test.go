package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kerneltest"
	"github.com/mrmaxsteel/mindspec/internal/panel"
)

// The observer is a test-only, one-shot fault hook. Obstruct the destination
// after validation so the real filesystem write fails, then remove the fault.
// Existing files are saved and restored, never truncated by the test.
func panelPublicationFault(t *testing.T, dir, point string, arm func()) (*bool, *[]string, func()) {
	t.Helper()
	fired := false
	events := []string{}
	path := filepath.Join(dir, map[string]string{"archive": "BRIEF-round-1.md", "ledger": "dispositions.jsonl", "snapshot": panel.FileName, "brief": "BRIEF.md"}[point])
	saved := filepath.Join(t.TempDir(), "saved")
	hadFile := false
	restoreHook := panel.SetDispositionLockHookForTest(func(event string, _ bool) {
		if !strings.HasPrefix(event, "create:") {
			return
		}
		events = append(events, strings.TrimPrefix(event, "create:"))
		if event == "create:ledger" && arm != nil {
			arm()
			arm = nil
		}
		if event != "create:"+point || fired {
			return
		}
		fired = true
		if _, err := os.Stat(path); err == nil {
			hadFile = true
			if err := os.Rename(path, saved); err != nil {
				t.Fatal(err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	})
	t.Cleanup(restoreHook)
	clear := func() {
		if !fired {
			return
		}
		if err := os.Rename(path, filepath.Join(t.TempDir(), "fault")); err != nil {
			t.Fatal(err)
		}
		if hadFile {
			if err := os.Rename(saved, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	return &fired, &events, clear
}

func TestS134PanelKernelPublicationFaults(t *testing.T) {
	for _, n := range []int{1, 2} {
		for _, reuse := range []bool{false, true} {
			points := []string{"ledger", "snapshot", "brief", "registration"}
			if n == 2 {
				points = append(points, "archive")
			}
			if reuse {
				points = append(points, "orphan-1", "orphan-2")
			} else {
				points = append(points, "slot-1", "slot-2")
			}
			for _, point := range points {
				t.Run(fmt.Sprintf("round-%d/reuse-%t/%s", n, reuse, point), func(t *testing.T) {
					f, gate, head := kernelPanelFixtureIDs(t, false)
					kernelPanelAuthorise(f, gate, head, 1, 2)
					s135Runner(t, f)
					args := []string{"--bead", f.Items[0]}
					dir := filepath.Join(f.SpecDir, "reviews", "review")
					var priorBrief []byte
					if n == 2 {
						out, err := kernelPanelCreate(t, f, "review", args...)
						kernelPanelRequire(t, out, err)
						priorBrief, err = os.ReadFile(filepath.Join(dir, "BRIEF.md"))
						f.Must(err)
						kernelPanelAuthorise(f, gate, head, n, 2)
					}
					var orphans []string
					if reuse {
						args = append(args, "--reuse-orphan-slots")
						for i := 1; i <= 2; i++ {
							id := fmt.Sprintf("%s.r%d.R%d", gate, n, i)
							f.Create(id, gate)
							orphans = append(orphans, id)
							f.Must(f.Store.WriteMetadata(id, kernel.Metadata(kernel.KeyLease, kernel.LeaseRecord{Generation: 3, TokenHash: "old", SubmissionSHA256: "old-submission", Expires: kernel.Now().Add(time.Hour)})))
						}
					}
					var arm func()
					storeFired := false
					if strings.HasPrefix(point, "orphan-") || strings.HasPrefix(point, "slot-") || point == "registration" {
						arm = func() {
							f.Fake.Hook = func(a []string) error {
								match := false
								if len(a) > 1 && a[0] == "update" {
									match = point == "registration" && a[1] == f.ID(gate)
									if point == "orphan-1" {
										match = a[1] == f.ID(orphans[0])
									}
									if point == "orphan-2" {
										match = a[1] == f.ID(orphans[1])
									}
								}
								if len(a) > 1 && a[0] == "create" && strings.HasPrefix(point, "slot-") {
									for i, arg := range a {
										if arg != "--metadata" || i+1 == len(a) {
											continue
										}
										raw := []byte(a[i+1])
										if strings.HasPrefix(a[i+1], "@") {
											var err error
											raw, err = os.ReadFile(strings.TrimPrefix(a[i+1], "@"))
											f.Must(err)
										}
										var metadata map[string]any
										f.Must(json.Unmarshal(raw, &metadata))
										slot := strings.TrimPrefix(point, "slot-")
										match = metadata[kernel.KeyID] == fmt.Sprintf("%s.r%d.R%s", gate, n, slot)
									}
								}
								if match {
									storeFired = true
									f.Fake.Hook = nil
									return fmt.Errorf("injected write failure at %s", point)
								}
								return nil
							}
						}
					}

					fired, events, clear := panelPublicationFault(t, dir, point, arm)
					out, err := kernelPanelCreate(t, f, "review", args...)
					if err == nil {
						t.Fatalf("write fault was not reached: %s", out)
					}
					if point == "registration" || strings.HasPrefix(point, "orphan-") || strings.HasPrefix(point, "slot-") {
						if !storeFired || !strings.Contains(err.Error(), "injected write failure") {
							t.Fatalf("wrong fault: fired=%t err=%v", storeFired, err)
						}
					} else if !*fired {
						t.Fatalf("file fault not reached: %v", err)
					}
					clear()
					f.Fake.FailWrite = 0
					reg, has, err := kernel.Decode[kernel.RegistrationRecord](f.State().Records[gate].Metadata, kernel.KeyRegistration)
					f.Must(err)
					if has && reg.Round >= n {
						t.Fatal("failed create wrote registration")
					}
					firstEvents := append([]string(nil), (*events)...)
					*events = nil
					out, err = kernelPanelCreate(t, f, "review", args...)
					if err != nil {
						t.Fatalf("same-command retry did not converge: %s %v", out, err)
					}
					lastWrite := -1
					for i, call := range f.Fake.Calls {
						if kerneltest.IsWrite(call) {
							lastWrite = i
						}
					}
					if lastWrite < 0 || f.Fake.MetadataWrites[lastWrite][kernel.KeyRegistration] == nil {
						t.Fatal("registration was not the last store write")
					}
					state := f.State()
					reg, has, err = kernel.Decode[kernel.RegistrationRecord](state.Records[gate].Metadata, kernel.KeyRegistration)
					f.Must(err)
					if !has || reg.Round != n || reg.Subject != head || reg.Slug != "review" || !reflect.DeepEqual(reg.Slots, []string{"R1", "R2"}) {
						t.Fatalf("wrong registration: %+v", reg)
					}
					p := panel.ReadRegistration(dir)
					f.Must(p.Err)
					if p.Panel.Round != n || len(p.Panel.Roster) != 2 || p.Panel.Roster[0].Slot != "R1" || p.Panel.Roster[1].Slot != "R2" || p.Panel.Roster[0].Model != "test-model" {
						t.Fatalf("wrong snapshot: %+v", p.Panel)
					}
					brief, err := os.ReadFile(filepath.Join(dir, "BRIEF.md"))
					f.Must(err)
					if !bytes.Contains(brief, []byte(fmt.Sprintf("Round**: %d", n))) {
						t.Fatal("wrong brief round")
					}
					if n == 2 {
						archive, err := os.ReadFile(filepath.Join(dir, "BRIEF-round-1.md"))
						f.Must(err)
						if !bytes.Equal(archive, priorBrief) {
							t.Fatal("previous brief was lost")
						}
					}
					lines, err := panel.ReadLedger(dir)
					f.Must(err)
					counts := map[int]int{}
					for _, line := range lines {
						var r panel.RoundRecord
						f.Must(json.Unmarshal(line, &r))
						if r.Record != panel.RecordRound {
							continue
						}
						counts[r.Round]++
						if r.Round == n && reuse {
							var fields struct {
								OrphanSlots []string `json:"orphan_slots"`
							}
							f.Must(json.Unmarshal(line, &fields))
							if !reflect.DeepEqual(fields.OrphanSlots, orphans) {
								t.Fatalf("first slot decisions were not published: %v want %v", fields.OrphanSlots, orphans)
							}
						}
					}
					if len(counts) != n || counts[n] != 1 {
						t.Fatalf("duplicate or missing round: %v", counts)
					}
					for _, id := range orphans {
						lease, _, err := kernel.Decode[kernel.LeaseRecord](state.Records[id].Metadata, kernel.KeyLease)
						f.Must(err)
						subject, _, err := kernel.Decode[kernel.Subject](state.Records[id].Metadata, kernel.KeySubject)
						f.Must(err)
						if lease.Generation != 3 || lease.TokenHash != "" || lease.SubmissionSHA256 != "" || lease.Ended == "" || subject.Commit != head {
							t.Fatalf("old lease survived: %+v %+v", lease, subject)
						}
					}
					// The round record publishes the completed files, before any store write.
					completeEvents := *events
					if len(completeEvents) == 0 {
						completeEvents = firstEvents
					}
					if len(completeEvents) < 3 || !reflect.DeepEqual(completeEvents[len(completeEvents)-3:], []string{"snapshot", "brief", "ledger"}) {
						t.Fatalf("round ledger was not the last file write: %v", completeEvents)
					}
				})
			}
		}
	}
}

func TestS134PanelKernelResumeSlotDecisions(t *testing.T) {
	t.Run("closed-before-publication-stays-skipped", func(t *testing.T) {
		f, gate, head := kernelPanelFixtureIDs(t, false)
		kernelPanelAuthorise(f, gate, head, 1, 2)
		s135Runner(t, f)
		skipped := gate + ".r1.R1"
		f.Create(skipped, gate)
		f.Must(f.Store.SetStatusIf(skipped, "open", "closed"))
		// The reducer creates the next open attempt. Fail the first orphan write,
		// after that reducer write and after file publication.
		t.Cleanup(panel.SetDispositionLockHookForTest(func(event string, _ bool) {
			if event == "create:brief" {
				f.Fake.FailWrite = f.Fake.Writes + 1
			}
		}))
		args := []string{"--bead", f.Items[0], "--reuse-orphan-slots"}
		_, err := kernelPanelCreate(t, f, "review", args...)
		if err == nil || !strings.Contains(err.Error(), "injected write failure") {
			t.Fatalf("missing orphan fault: %v", err)
		}
		f.Fake.FailWrite = 0
		out, err := kernelPanelCreate(t, f, "review", args...)
		kernelPanelRequire(t, out, err)
		if f.State().Records[skipped].Status != "closed" || f.State().Records[skipped].Metadata[kernel.KeySubject] != nil {
			t.Fatal("retry took the skipped slot")
		}
	})
	for _, reuse := range []bool{true, false} {
		t.Run(fmt.Sprintf("taken-then-raw-closed/reuse-%t", reuse), func(t *testing.T) {
			f, gate, head := kernelPanelFixtureIDs(t, false)
			kernelPanelAuthorise(f, gate, head, 1, 2)
			s135Runner(t, f)
			step := gate + ".r1.R1"
			f.Create(step, gate)
			args := []string{"--bead", f.Items[0], "--reuse-orphan-slots"}
			f.Fake.FailWrite = f.Fake.Writes + 1
			_, err := kernelPanelCreate(t, f, "review", args...)
			if err == nil || !strings.Contains(err.Error(), "injected write failure") {
				t.Fatalf("missing fault: %v", err)
			}
			f.Fake.FailWrite = 0
			f.Must(f.Store.SetStatusIf(step, "open", "closed"))
			dir := filepath.Join(f.SpecDir, "reviews", "review")
			files := map[string][]byte{}
			for _, name := range []string{panel.FileName, "BRIEF.md", "dispositions.jsonl"} {
				files[name], err = os.ReadFile(filepath.Join(dir, name))
				f.Must(err)
			}
			before := kerneltest.Snapshot(t, f)
			writes := f.Fake.Writes
			if !reuse {
				args = args[:len(args)-1]
			}
			_, err = kernelPanelCreate(t, f, "review", args...)
			if err == nil || !strings.Contains(err.Error(), step) || !strings.Contains(err.Error(), "is closed") {
				t.Fatalf("missing named closed-slot refusal: %v", err)
			}
			if f.Fake.Writes != writes || kerneltest.Snapshot(t, f) != before {
				t.Fatal("refused retry wrote store")
			}
			for name, data := range files {
				got, e := os.ReadFile(filepath.Join(dir, name))
				f.Must(e)
				if !bytes.Equal(got, data) {
					t.Fatalf("refusal changed %s", name)
				}
			}
		})
	}
}
