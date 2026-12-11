package panel

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestS135ToolServerStdioCLI(t *testing.T) {
	target, token, data, _ := toolFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	exe := filepath.Join(t.TempDir(), "mindspec")
	build := exec.CommandContext(ctx, "go", "build", "-o", exe, "./cmd/mindspec")
	build.Dir = filepath.Join("..", "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build tool server: %v\n%s", err, out)
	}
	var v VerdictV2
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	var input []byte
	for i, variant := range []string{"slot", "round", "schema", "valid"} {
		copy := v
		switch variant {
		case "slot":
			copy.Slot = "R2"
		case "round":
			copy.Round = 2
		case "schema":
			copy.Model = ""
		}
		payload, err := json.Marshal(copy)
		if err != nil {
			t.Fatal(err)
		}
		input = append(input, toolMessage(t, i+1, map[string]any{"payload": json.RawMessage(payload)})...)
	}
	rawTarget, err := json.Marshal(target)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "tool-server", "--root", filepath.Dir(target.Dir), "--target", string(rawTarget))
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "MINDSPEC_") {
			cmd.Env = append(cmd.Env, value)
		}
	}
	cmd.Env = append(cmd.Env, ToolTokenVariable+"="+token)
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("stdio server failed: %v\n%s", err, stderr.Bytes())
	}
	decoder := json.NewDecoder(bytes.NewReader(out))
	for i := 0; i < 4; i++ {
		var response struct {
			ID     int
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := decoder.Decode(&response); err != nil || response.ID != i+1 || response.Result.IsError != (i < 3) {
			t.Fatalf("unexpected reply %d: %v", i+1, err)
		}
		if i == 2 && (len(response.Result.Content) != 1 || !bytes.Contains([]byte(response.Result.Content[0].Text), []byte("/model"))) {
			t.Fatal("schema error was not returned")
		}
	}
	latest, err := LatestSubmissions(target.Dir, 1)
	if err != nil || len(latest) != 1 || latest["R1"].Attempt != 1 {
		t.Fatal("valid in-session retry was not stored")
	}
}
