//go:build !windows

package panellaunch

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
)

// TestRealCodexActor forwards the launch to the real codex. A private socket
// gives the test the token in memory, so it can scan for leaks after launch.
func TestRealCodexActor(t *testing.T) {
	socket := os.Getenv("PANEL_REAL_TOKEN_SOCKET")
	if socket == "" {
		return
	}
	conn, err := net.Dial("tcp", socket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(conn, os.Getenv(panel.ToolTokenVariable)); err != nil {
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	var argv []string
	for i, arg := range os.Args {
		if arg == "--" {
			argv = os.Args[i+1:]
			break
		}
	}
	if len(argv) == 0 {
		t.Fatal("missing codex args")
	}
	if os.Getenv("PANEL_REAL_MUTATION") == "env_vars" {
		for i := range argv {
			if strings.HasPrefix(argv[i], "mcp_servers.mindspec.env_vars=") {
				argv[i] = `mcp_servers.mindspec.env_vars=["MINDSPEC_WRONG_TOKEN"]`
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("PANEL_REAL_CODEX_PATH"), argv...)
	cmd.Env = os.Environ()
	if os.Getenv("PANEL_REAL_MUTATION") == "child_env" {
		cmd.Env = ChildEnv(cmd.Env)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal("codex process failed: ", err)
	}
}

func TestRealCodexToolServer(t *testing.T) {
	if os.Getenv("MINDSPEC_REAL_CODEX") != "1" {
		t.Skip("set MINDSPEC_REAL_CODEX=1 on the host to run the real codex proof")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal("MINDSPEC_REAL_CODEX=1 requires the codex binary: ", err)
	}
	if runtime.GOOS != "darwin" {
		t.Fatal("the real codex proof requires a macOS host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Minute)
	defer cancel()
	source, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	mindspec := filepath.Join(bin, "mindspec")
	build := func(output, pkg string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, "go", "build", "-o", output, pkg)
		cmd.Dir = source
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}
	build(mindspec, "./cmd/mindspec")
	build(filepath.Join(bin, "bd"), "./internal/next/kernel/kerneltest/fakebd")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(bin, "codex-wrapper")
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+quote(exe)+" -test.run=^TestRealCodexActor$ -- \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, mutation := range []string{"none", "env_vars", "child_env"} {
		t.Run(mutation, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			write := func(path, data string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.CommandContext(ctx, "git", args...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("fixture git: %v\n%s", err, out)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q", "-b", "main")
			write(filepath.Join(root, ".gitignore"), ".mindspec-scratch/\n")
			write(filepath.Join(root, "README.md"), "Local tool submission proof.\n")
			git("add", ".gitignore", "README.md")
			git("-c", "user.name=Tool Test", "-c", "user.email=tool@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture")
			sha := git("rev-parse", "HEAD")
			cfg := map[string]any{"panel": map[string]any{"isolation_root": ".mindspec-scratch", "runners": []config.Runner{{Family: "codex", Kind: "process", ToolAttach: "codex", Argv: []string{wrapper, "exec", "-s", "workspace-write", "--skip-git-repo-check", "--model", "{model}", "-c", `model_reasoning_effort="low"`, "-"}, Prompt: "stdin"}}}}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(root, ".mindspec", "config.yaml"), string(raw))
			dir := filepath.Join(root, "review", "proof")
			model := "gpt-6.1-sol"
			if value := os.Getenv("MINDSPEC_REAL_CODEX_MODEL"); value != "" {
				model = value
			}
			if err := panel.Create(dir, panel.CreateInput{Target: "main", Gate: "adhoc", Round: 1, ReviewedHeadSHA: sha, SubjectDigest: "sha256:proof", Roster: []panel.RosterSlot{{Slot: "R1", Family: "codex", Model: model, Lens: "adversarial"}, {Slot: "R2", Family: "harness", Model: "local", Lens: "adversarial"}}}); err != nil {
				t.Fatal(err)
			}
			v := paneltest.Verdict("APPROVE")
			v.ReviewedSHA, v.Model = sha, model
			write(filepath.Join(dir, "BRIEF.md"), "Call the mindspec_submit MCP tool once with this exact JSON object as payload. Do not run shell commands. If the tool reports a missing environment variable, stop.\n"+string(paneltest.Bytes(t, v))+"\n")
			layout, err := panel.NewSlotLayout(root, ".mindspec-scratch", "", "proof", 1, "R1")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, ".mindspec-scratch"), 0o700); err != nil {
				t.Fatal(err)
			}
			// The wrapper sends the token only through this memory channel.
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			socket := listener.Addr().String()
			defer listener.Close()
			if err := listener.SetDeadline(time.Now().Add(3 * time.Minute)); err != nil {
				t.Fatal(err)
			}
			tokenCh := make(chan string, 1)
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					tokenCh <- ""
					return
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(time.Minute))
				data, _ := io.ReadAll(io.LimitReader(conn, 1024))
				tokenCh <- string(data)
			}()
			store := filepath.Join(root, "fake-store.json")
			write(store, "{}")
			cmd := exec.CommandContext(ctx, mindspec, "panel", "launch", "proof", "R1")
			cmd.Dir = root
			cmd.Env = append(ChildEnv(os.Environ()), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false", "MINDSPEC_TEST_FULL_BD=1", "MINDSPEC_TEST_FAKE_STORE="+store, "PANEL_REAL_TOKEN_SOCKET="+socket, "PANEL_REAL_CODEX_PATH="+codex, "PANEL_REAL_MUTATION="+mutation)
			out, launchErr := cmd.CombinedOutput()
			_ = listener.Close()
			token := <-tokenCh
			if len(token) != 64 {
				t.Fatal("launcher did not supply a token to codex")
			}
			latest, err := panel.LatestSubmissions(dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			events, err := panel.SlotAttempts(dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(events["R1"]) != 2 || !panel.TokenMatches(token, events["R1"][0].TokenSHA256) {
				t.Fatal("launch lacks a bound attempt")
			}
			end := events["R1"][1]
			if mutation == "none" {
				if launchErr != nil || latest["R1"].Attempt != 1 || latest["R1"].Via != "launch" || end.Status != "submitted" || end.Seq != latest["R1"].Seq {
					t.Fatalf("real tool submission failed: %v\n%s", launchErr, out)
				}
			} else if launchErr == nil || latest["R1"].Seq != 0 || end.Status != "no_result" || !bytes.Contains(out, []byte(panel.ToolTokenVariable)) {
				t.Fatalf("mutation did not end with no result: %v\n%s", launchErr, out)
			}
			paneltest.AssertTokenAbsent(t, token, root, layout.Dir, dir)
			if bytes.Contains(out, []byte(token)) {
				t.Fatal("credential in command output")
			}
		})
	}
}
