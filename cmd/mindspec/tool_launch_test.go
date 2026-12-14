//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/panel/paneltest"
	"github.com/mrmaxsteel/mindspec/internal/panellaunch"
)

func attachTarget(t *testing.T, argv []string) (string, panel.ToolTarget) {
	t.Helper()
	for _, arg := range argv {
		if strings.HasPrefix(arg, "mcp_servers.mindspec.args=") {
			var args []string
			if err := json.Unmarshal([]byte(strings.TrimPrefix(arg, "mcp_servers.mindspec.args=")), &args); err != nil {
				t.Fatal(err)
			}
			var target panel.ToolTarget
			if len(args) != 5 || json.Unmarshal([]byte(args[4]), &target) != nil {
				t.Fatal("invalid bound target")
			}
			return args[2], target
		}
	}
	t.Fatal("missing bound server args")
	return "", panel.ToolTarget{}
}

// TestPanelToolActor is a local process fake. It uses the actual protocol and
// backend, with the environment inherited through the real supervisor.
func TestPanelToolActor(t *testing.T) {
	path := ""
	for i, arg := range os.Args {
		if arg == "--payload" && i+1 < len(os.Args) {
			path = os.Args[i+1]
		}
	}
	if path == "" {
		return
	}
	root, target := attachTarget(t, os.Args)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := localToolCall(root, target, os.Getenv(panel.ToolTokenVariable), data); err != nil {
		t.Fatal(err)
	}
}

func localToolCall(root string, target panel.ToolTarget, token string, payload []byte) error {
	call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": panel.SubmitTool, "arguments": map[string]any{"payload": json.RawMessage(payload)}}})
	if err != nil {
		return err
	}
	server := panel.ToolServer{Bound: &target, Token: token, Backend: commandToolBackend{root: root}}
	var out bytes.Buffer
	if err := server.Serve(bytes.NewReader(append(call, '\n')), &out); err != nil {
		return err
	}
	var response struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		return err
	}
	if response.Result.IsError {
		return &toolCallError{response.Result.Content[0].Text}
	}
	return nil
}

type toolCallError struct{ text string }

func (e *toolCallError) Error() string { return e.text }

func TestS135LaunchToolCall(t *testing.T) {
	t.Run("token secrecy", TestS135Token)
	f := newLaunchFixture(t)
	if out, err := f.run(t, false); err != nil {
		t.Fatalf("launch: %v %s", err, out)
	}
	latest := f.latest(t)
	if latest.Seq != 1 || latest.Attempt != 1 || latest.Via != "launch" {
		t.Fatal("tool result not bound to attempt")
	}
	events := f.events(t)
	if len(events) != 2 || events[1].Status != "submitted" || events[1].Seq != latest.Seq {
		t.Fatal("attempt not submitted")
	}
	if _, err := f.run(t, true); err != nil {
		t.Fatal("identical replacement: ", err)
	}
	events = f.events(t)
	if len(events) != 4 || events[3].Attempt != 2 || events[3].Status != "submitted" || events[3].Seq != latest.Seq+1 {
		t.Fatal("identical verdict not bound to replacement attempt")
	}
	if replacement := f.latest(t); replacement.Attempt != 2 || replacement.Seq != latest.Seq+1 {
		t.Fatal("replacement verdict kept the old attempt")
	}
}

func TestS135LaunchNoToolCall(t *testing.T) {
	for _, output := range []string{"file", "stdout"} {
		t.Run(output, func(t *testing.T) {
			f := newLaunchFixture(t)
			f.configure(t, output, "", "")
			raw := string(paneltest.Bytes(t, f.v))
			for k := 1; k <= 2; k++ {
				verdictPath := filepath.Join(f.layout(t).AttemptDir(k), "verdict.json")
				f.scriptBody(t, `prompt_file=""
for arg in "$@"; do case "$arg" in */prompt.md) prompt_file="$arg";; esac; done
if [ -n "$prompt_file" ]; then prompt=$(cat "$prompt_file"); else prompt=$(cat); fi
nonce=$(printf '%s\n' "$prompt" | sed -n 's/^MINDSPEC-VERDICT-BEGIN //p')
if [ -z "$nonce" ]; then nonce=n; fi
cat > `+shellQuoteTarget(verdictPath)+` <<'PAYLOAD'
`+raw+`
PAYLOAD
printf 'MINDSPEC-VERDICT-BEGIN %s\n' "$nonce"
cat `+shellQuoteTarget(verdictPath)+`
printf '\nMINDSPEC-VERDICT-END %s\n' "$nonce"`)
				_, err := f.run(t, false)
				if err == nil || !strings.Contains(err.Error(), "no result") || !strings.Contains(err.Error(), "recovery: mindspec panel launch 'run' 'R1'") {
					t.Fatalf("missing launch recovery: %v", err)
				}
				if f.latest(t).Seq != 0 {
					t.Fatal("file or stdout was submitted")
				}
				events := f.events(t)
				if len(events) != k*2 || events[len(events)-1].Status != "no_result" || events[len(events)-1].Attempt != k {
					t.Fatal("recovery did not start a new attempt")
				}
			}
		})
	}
}

func TestS135LaunchNoVar(t *testing.T) {
	f := newLaunchFixture(t)
	original := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = original })
	panelLaunchProcessFn = func(in panellaunch.Request) error { in.ToolToken = ""; return original(in) }
	_, err := f.run(t, false)
	recovery := ""
	if err != nil {
		_, recovery, _ = strings.Cut(err.Error(), "\nrecovery: ")
	}
	if err == nil || !strings.Contains(recovery, panel.ToolTokenVariable) || !strings.Contains(recovery, "panel launch") {
		t.Fatalf("missing no-variable recovery: %v", err)
	}
	if f.latest(t).Seq != 0 || f.events(t)[1].Status != "no_result" {
		t.Fatal("missing variable stored a result")
	}
}

func TestS135Token(t *testing.T) {
	f := newLaunchFixture(t)
	original := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = original })
	token := ""
	panelLaunchProcessFn = func(in panellaunch.Request) error {
		token = in.ToolToken
		for _, arg := range in.Argv {
			if strings.Contains(arg, token) {
				t.Fatal("token in argv")
			}
		}
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(raw, []byte(token)) {
			t.Fatal("token in supervisor message")
		}
		return original(in)
	}
	if _, err := f.run(t, false); err != nil {
		t.Fatal(err)
	}
	events := f.events(t)
	if !panel.TokenMatches(token, events[0].TokenSHA256) || events[0].TokenSHA256 == token {
		t.Fatal("store has no token hash")
	}
	common := slotTestGit(t, f.root, "rev-parse", "--git-common-dir")
	if !filepath.IsAbs(common) {
		common = filepath.Join(f.root, common)
	}
	paneltest.AssertTokenAbsent(t, token, f.root, common, f.layout(t).Dir, f.dir)
}

func TestS135NoToolAttach(t *testing.T) {
	f := newLaunchFixture(t)
	original := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = original })
	panelLaunchProcessFn = func(panellaunch.Request) error { return &toolCallError{"runner must not start"} }
	slotWrite(t, filepath.Join(f.root, ".mindspec", "config.local.yaml"), "panel: {runners: [{family: a, kind: process, argv: [codex, exec], prompt: stdin}]}\n")
	config.ResetCache()
	var warnings bytes.Buffer
	config.SetWarningWriter(&warnings)
	t.Cleanup(func() { config.SetWarningWriter(os.Stderr) })
	if _, err := config.Load(f.root); err != nil {
		t.Fatal(err)
	}
	if warnings.String() != "warning: runner \"a\": process runner has no tool_attach\n" {
		t.Fatal("missing runner warning")
	}
	_, err := f.run(t, false)
	if err == nil || !strings.Contains(err.Error(), "tool_attach: codex") || !strings.Contains(err.Error(), "kind: harness") || len(f.events(t)) != 0 {
		t.Fatalf("missing launch refusal: %v", err)
	}
}

func TestS135OutputWarning(t *testing.T) {
	f := newLaunchFixture(t)
	f.configure(t, "ignored-value", "", "")
	var warnings bytes.Buffer
	config.SetWarningWriter(&warnings)
	t.Cleanup(func() { config.SetWarningWriter(os.Stderr) })
	if _, err := config.Load(f.root); err != nil {
		t.Fatal(err)
	}
	if strings.Count(warnings.String(), "warning:") != 1 || !strings.Contains(warnings.String(), "output") {
		t.Fatal("missing output warning")
	}
}

func TestS135NoPanelRecover(t *testing.T) {
	for _, cmd := range panelCmd.Commands() {
		if cmd.Name() == "recover" {
			t.Fatal("retired command is registered")
		}
	}
	out, err := runPanelVerbCmd("recover", "run", "R1")
	if err == nil || !strings.Contains(out+err.Error(), "unknown command") {
		t.Fatal("retired command accepted")
	}
}

func testToolActorCommand(t *testing.T, payload string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return shellQuoteTarget(exe) + " -test.run=^TestPanelToolActor$ -- --payload " + shellQuoteTarget(payload) + ` "$@"`
}

func TestS135LaunchDraftOnly(t *testing.T) {
	testLaunchUnusableFinal(t, "draft", "APPROVE")
}

func TestS135LaunchVoidOnly(t *testing.T) {
	testLaunchUnusableFinal(t, "final", "VOID")
}

func testLaunchUnusableFinal(t *testing.T, status, verdict string) {
	t.Helper()
	f := newLaunchFixture(t)
	f.v.Status, f.v.Verdict = status, verdict
	if verdict == "VOID" {
		reason := "No verdict"
		f.v.VoidReason = &reason
	}
	if _, err := panel.ParseVerdictV2(paneltest.Bytes(t, f.v)); err != nil {
		t.Fatal(err)
	}
	f.runner(t, "", 0)
	for attempt := 1; attempt <= 2; attempt++ {
		out, err := runPanelVerbCmd("launch", "run", "R1")
		recovery := "recovery: mindspec panel launch 'run' 'R1'"
		if err == nil || !strings.Contains(err.Error(), "no result") || !strings.Contains(out, recovery) || strings.Contains(out, "--replace") {
			t.Fatalf("unusable result needs a new attempt: err=%v output=%q", err, out)
		}
		events := f.events(t)
		if len(events) != attempt*2 || events[len(events)-1].Attempt != attempt || events[len(events)-1].Status != "no_result" {
			t.Fatalf("unusable result ended as submitted: %+v", events)
		}
		sub := f.latest(t)
		if sub.Seq == 0 || sub.Status != status || sub.Verdict != verdict {
			t.Fatalf("payload was not stored: %+v", sub)
		}
	}
}

func TestS135LaunchExistingEnd(t *testing.T) {
	f := newLaunchFixture(t)
	old := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = old })
	panelLaunchProcessFn = func(in panellaunch.Request) error {
		if err := in.Register(func() (int, error) { return os.Getpid(), nil }); err != nil {
			return err
		}
		end := f.events(t)[0].LaunchRecord
		end.Status = "launch_failed"
		paneltest.Seed(t, f.dir, end)
		return nil
	}
	_, err := f.run(t, false)
	if err == nil || !strings.Contains(err.Error(), "already ended with launch_failed") {
		t.Errorf("conflicting end needs a clear error: %v", err)
	}
	if events := f.events(t); len(events) != 2 || events[1].Status != "launch_failed" {
		t.Errorf("launcher wrote a second end: %+v", events)
	}
}

func TestS135LaunchOrphanExistingEnd(t *testing.T) {
	for _, status := range []string{"launch_failed", "no_result"} {
		t.Run(status, func(t *testing.T) {
			f := newLaunchFixture(t)
			oldRun, oldStop := panelLaunchProcessFn, panelLaunchStopOrphan
			t.Cleanup(func() { panelLaunchProcessFn, panelLaunchStopOrphan = oldRun, oldStop })
			panelLaunchProcessFn = func(in panellaunch.Request) error {
				if err := in.Register(func() (int, error) { return os.Getpid(), nil }); err != nil {
					return err
				}
				return os.ErrClosed
			}
			if _, err := f.run(t, false); err == nil {
				t.Fatal("orphan setup did not interrupt launch")
			}
			panelLaunchStopOrphan = func(dir string, _ int) error {
				end, err := attemptOutcome(dir, f.events(t)[0].LaunchRecord, status)
				if err != nil {
					return err
				}
				paneltest.Seed(t, f.dir, end)
				return nil
			}
			err := checkProcessOrphans(f.root, panel.Registration{Dir: f.dir, Panel: f.p}, f.layout(t))
			if status == "launch_failed" && err != nil {
				t.Errorf("same end refused: %v", err)
			}
			if status != "launch_failed" && (err == nil || !strings.Contains(err.Error(), "already ended with no_result")) {
				t.Errorf("conflicting end needs a clear error: %v", err)
			}
			if events := f.events(t); len(events) != 2 || events[1].Status != status {
				t.Errorf("orphan check wrote a second end: %+v", events)
			}
		})
	}
}

func TestS135LaunchOrphanDraft(t *testing.T) {
	f := newLaunchFixture(t)
	f.v.Status = "draft"
	f.runner(t, "", 0)
	old := panelLaunchProcessFn
	t.Cleanup(func() { panelLaunchProcessFn = old })
	panelLaunchProcessFn = func(in panellaunch.Request) error {
		if err := panellaunch.Run(in); err != nil {
			return err
		}
		return os.ErrClosed
	}
	if _, err := f.run(t, false); err == nil {
		t.Fatal("orphan setup did not interrupt launch")
	}
	if err := checkProcessOrphans(f.root, panel.Registration{Dir: f.dir, Panel: f.p}, f.layout(t)); err != nil {
		t.Fatal(err)
	}
	if events := f.events(t); len(events) != 2 || events[1].Status != "launch_failed" {
		t.Fatalf("draft orphan ended as submitted: %+v", events)
	}
	if sub := f.latest(t); sub.Seq == 0 || sub.Status != "draft" {
		t.Fatalf("draft missing: %+v", sub)
	}
}

func TestS135LaunchFinalBeforeRegister(t *testing.T) {
	for _, stage := range []string{"initial", "slot", "register"} {
		t.Run(stage, func(t *testing.T) {
			f := newLaunchFixture(t)
			oldRun, oldLock := panelLaunchProcessFn, panelLaunchAcquireSlotLock
			t.Cleanup(func() { panelLaunchProcessFn, panelLaunchAcquireSlotLock = oldRun, oldLock })
			var hostLedger []byte
			var hostEvents []panel.SlotAttempt
			storeFinal := func() {
				target := panel.SubmitTarget{Dir: f.dir, Panel: "run", Slot: "R1", Round: 1, Token: paneltest.Dispatch(t, f.dir, "R1", "", 0)}
				if _, err := panel.Submit(target, paneltest.Bytes(t, f.v), paneltest.Resolve); err != nil {
					t.Fatal(err)
				}
				hostLedger = slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))
				hostEvents = f.events(t)
			}
			locked, registered, spawned := false, false, false
			panelLaunchAcquireSlotLock = func(path string) (*panel.SlotLock, error) {
				locked = true
				lock, err := oldLock(path)
				if err == nil && stage == "slot" {
					storeFinal()
				}
				return lock, err
			}
			panelLaunchProcessFn = func(in panellaunch.Request) error {
				registered = true
				if stage == "register" {
					// Both launch checks passed. A concurrent submit stores a final.
					storeFinal()
				}
				return in.Register(func() (int, error) {
					spawned = true
					return os.Getpid(), nil
				})
			}
			if stage == "initial" {
				storeFinal()
			}
			_, err := f.run(t, false)
			if err == nil || !strings.Contains(err.Error(), "slot already has a final submission") || !strings.Contains(err.Error(), "mindspec panel launch 'run' 'R1' --replace") {
				t.Errorf("final needs replacement recovery: %v", err)
			}
			if locked != (stage != "initial") || registered != (stage == "register") || spawned {
				t.Errorf("lock reached=%v, registration reached=%v, spawn called=%v", locked, registered, spawned)
			}
			if !reflect.DeepEqual(hostEvents, f.events(t)) {
				t.Error("refused launch wrote attempt records")
			}
			if !bytes.Equal(hostLedger, slotRead(t, filepath.Join(f.dir, "dispositions.jsonl"))) {
				t.Error("refused launch changed the concurrent host submission")
			}
			if sub := f.latest(t); sub.Seq != 1 || !sub.UsableFinal() {
				t.Fatalf("concurrent final missing: %+v", sub)
			}
		})
	}
}
