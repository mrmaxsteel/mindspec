package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCreatePublicationAtomicFiles(t *testing.T) {
	for _, name := range []string{"BRIEF-round-1.md", FileName, "BRIEF.md", "dispositions.jsonl"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "p")
			in := roundCreateInput()
			createMust(t, dir, in)
			priorBrief := createRead(t, dir, "BRIEF.md")
			path := filepath.Join(dir, name)
			before, readErr := os.ReadFile(path)
			if readErr != nil && !os.IsNotExist(readErr) {
				t.Fatal(readErr)
			}
			old := panelFileRenameHook
			t.Cleanup(func() { panelFileRenameHook = old })
			fired := false
			panelFileRenameHook = func(target string) error {
				if target == path && !fired {
					fired = true
					return fmt.Errorf("injected rename failure")
				}
				return nil
			}
			in.Round = 2
			err := Create(dir, in)
			if !fired || err == nil {
				t.Fatalf("rename fault was not reached: %v", err)
			}
			got, err := os.ReadFile(path)
			if os.IsNotExist(readErr) {
				if !os.IsNotExist(err) {
					t.Fatalf("failed write published a partial file: %q %v", got, err)
				}
			} else if err != nil || !bytes.Equal(before, got) {
				t.Fatalf("failed write replaced the old file: %q %v", got, err)
			}
			lines, err := ReadLedger(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(lines) != 1 {
				t.Fatal("failed publication appended its round")
			}
			createMust(t, dir, in)
			lines, err = ReadLedger(dir)
			if err != nil {
				t.Fatal(err)
			}
			counts := map[int]int{}
			for _, line := range lines {
				var r RoundRecord
				if err := json.Unmarshal(line, &r); err != nil {
					t.Fatal(err)
				}
				if r.Record == RecordRound {
					counts[r.Round]++
				}
			}
			if len(counts) != 2 || counts[1] != 1 || counts[2] != 1 {
				t.Fatalf("retry duplicated the round: %v", counts)
			}
			if createRead(t, dir, "BRIEF-round-1.md") != priorBrief {
				t.Fatal("retry lost previous brief")
			}
		})
	}
}
