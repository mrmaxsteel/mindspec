//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/panellaunch"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

func TestS135ToolServerEmptyRoot(t *testing.T) {
	f := newLaunchFixture(t)
	token := paneltest.Dispatch(t, f.dir, "R1", "", 0)
	target := panel.ToolTarget{Kind: "slot", Dir: f.dir, Panel: "run", Slot: "R1", Round: 1, Attempt: 1}
	other := t.TempDir()
	slotWrite(t, filepath.Join(other, ".mindspec/config.yaml"), "panel:\n  runners:\n    - family: other\n      kind: harness\n")
	withTestChdir(t, other)
	config.ResetCache()
	call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": panel.SubmitTool, "arguments": map[string]any{"target": target, "token": token, "payload": json.RawMessage(paneltest.Bytes(t, f.v))}}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s135RunInput(t, toolServerCmd, string(call)+"\n", "--root", "")
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal([]byte(out), &response); err != nil {
		t.Fatal(err)
	}
	if response.Result.IsError {
		t.Fatalf("empty-root server used the cwd repository: %s", response.Result.Content[0].Text)
	}
	latest, err := panel.LatestSubmissions(f.dir, 1)
	if err != nil || latest["R1"].Seq != 1 {
		t.Fatal("submission was not stored in the target repository")
	}
}

func TestS135ToolServerDetachedConfig(t *testing.T) {
	f := newLaunchFixture(t)
	// Put the process runner only in the spec checkout. The main checkout
	// has no runner for this family.
	data, err := os.ReadFile(filepath.Join(f.root, ".mindspec/config.local.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	slotWrite(t, filepath.Join(f.root, ".mindspec/config.local.yaml"), "{}\n")
	tree := filepath.Join(f.root, ".worktrees/worktree-spec-001-tool-config")
	slotTestGit(t, f.root, "worktree", "add", "-b", "spec/001-tool-config", tree, "HEAD")
	slotWrite(t, filepath.Join(tree, ".mindspec/config.yaml"), string(data))
	withTestChdir(t, tree)
	config.ResetCache()
	t.Run("shared tracker", func(t *testing.T) {
		t.Setenv("BEADS_DIR", "")
		slotWrite(t, filepath.Join(f.root, ".beads/config.yaml"), "types.custom: step\n")
		bin := t.TempDir()
		stub := filepath.Join(bin, "bd")
		slotWrite(t, stub, "#!/bin/sh\nprintf 'linked tracker probe' >&2\nexit 1\n")
		if err := os.Chmod(stub, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		if _, err := readPanelKernelState(tree, "001-tool-config"); err == nil || !strings.Contains(err.Error(), "linked tracker probe") {
			t.Fatalf("linked config root did not reach the shared tracker: %v", err)
		}
	})
	// Run the agent and its tool server in the detached slot checkout.
	f.runner(t, "cd "+shellQuoteTarget(f.layout(t).Tree), 0)
	original := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = original })
	panelLaunchProcessFn = func(in panellaunch.Request) error {
		root, _ := attachTarget(t, in.Argv)
		detached := f.layout(t).Tree
		if got := slotTestGit(t, detached, "rev-parse", "--abbrev-ref", "HEAD"); got != "HEAD" {
			t.Fatal("slot tree is not detached")
		}
		if got := workspace.ConfigRoot(f.root, detached); got != f.root {
			t.Fatal("fixture did not reach the main-config fallback")
		}
		if root != tree {
			t.Errorf("attach root = %s, want spec checkout %s", root, tree)
		}
		return original(in)
	}
	if out, err := f.run(t, false); err != nil {
		t.Fatalf("spec runner could not submit: %v %s", err, out)
	}
	if f.latest(t).Seq != 1 {
		t.Fatal("spec runner submission was not stored")
	}
}
