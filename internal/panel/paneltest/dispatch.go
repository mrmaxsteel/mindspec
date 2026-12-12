package paneltest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/panel"
)

// Dispatch seeds a host-issued attempt and returns its in-memory token.
func Dispatch(t testing.TB, dir, slot, step string, generation int) string {
	t.Helper()
	token, hash, err := panel.MintToken()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, panel.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var p panel.Panel
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	number, err := panel.NextAttemptNumber(dir, p.Round, slot, "")
	if err != nil {
		t.Fatal(err)
	}
	start := panel.LaunchRecord{Record: panel.RecordLaunch, Spec: panel.RecordSpec(p), Panel: filepath.Base(dir), Slot: slot, Round: p.Round, Attempt: number, Family: "harness", Model: "test-model", Status: "dispatched", RunnerKind: "harness", RunnerSource: "default", Step: step, Generation: generation, TokenSHA256: hash, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	Seed(t, dir, start)
	return token
}
