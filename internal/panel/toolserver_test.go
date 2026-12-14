package panel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestS135Token(t *testing.T) {
	token, hash, err := MintToken()
	if err != nil || len(token) != 64 || len(hash) != 64 || token == hash || !TokenMatches(token, hash) || TokenMatches(token+"x", hash) || TokenMatches("", hash) || TokenMatches(token, "bad") {
		t.Fatal("token mint or digest comparison failed")
	}
	other, _, err := MintToken()
	if err != nil || other == token {
		t.Fatal("token was reused")
	}
}

func toolFixture(t *testing.T) (ToolTarget, string, []byte, SlotToolBackend) {
	t.Helper()
	sub, data, resolve := submitFixture(t)
	token, hash, err := MintToken()
	if err != nil {
		t.Fatal(err)
	}
	start := submitLaunch(1, 1, "dispatched")
	start.TokenSHA256 = hash
	seedTestRecords(t, sub.Dir, start)
	dir := filepath.Join(t.TempDir(), "attempt-1")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return ToolTarget{Kind: "slot", Dir: sub.Dir, Spec: sub.Spec, Panel: sub.Panel, Slot: sub.Slot, Round: 1, Attempt: 1, AttemptDir: dir}, token, data, SlotToolBackend{Resolve: resolve}
}

func toolMessage(t *testing.T, id int, args map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]any{"name": SubmitTool, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	return append(raw, '\n')
}

func toolOtherSlot(t *testing.T, a ToolTarget, data []byte) (ToolTarget, string, []byte) {
	t.Helper()
	token, hash, err := MintToken()
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.Slot = "R2"
	start := submitLaunch(1, 1, "dispatched")
	start.Slot, start.TokenSHA256 = "R2", hash
	seedTestRecords(t, a.Dir, start)
	var v VerdictV2
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	v.Slot = "R2"
	data, err = json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseVerdictV2(data); err != nil {
		t.Fatal("slot B payload is not valid: ", err)
	}
	return b, token, data
}

func toolStoreSnapshot(dir string) ([][]byte, error) {
	var rows [][]byte
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rows = append(rows, append([]byte(path+"\x00"), raw...))
		return nil
	})
	return rows, err
}

func toolResults(t *testing.T, s ToolServer, input []byte) []struct {
	IsError bool
	Content []struct{ Text string }
} {
	t.Helper()
	var out bytes.Buffer
	if err := s.Serve(bytes.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	var results []struct {
		IsError bool
		Content []struct{ Text string }
	}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var response struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := dec.Decode(&response); err != nil {
			t.Fatal(err)
		}
		results = append(results, response.Result)
	}
	return results
}

func TestS135ToolServerStdio(t *testing.T) {
	target, token, data, backend := toolFixture(t)
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	var input []byte
	for i, change := range []struct {
		field string
		value any
	}{{"slot", "R2"}, {"round", 2}, {"model", ""}} {
		copy := map[string]any{}
		for k, value := range v {
			copy[k] = value
		}
		copy[change.field] = change.value
		input = append(input, toolMessage(t, i+1, map[string]any{"payload": copy})...)
	}
	input = append(input, toolMessage(t, 4, map[string]any{"payload": json.RawMessage(data)})...)
	results := toolResults(t, ToolServer{Bound: &target, Token: token, Backend: backend}, input)
	if len(results) != 4 {
		t.Fatal("missing replies")
	}
	for i, pointer := range []string{"/slot", "/round", "/model"} {
		if !results[i].IsError || !strings.Contains(results[i].Content[0].Text, pointer) {
			t.Fatalf("missing schema refusal for %s", pointer)
		}
	}
	if results[3].IsError {
		t.Fatal(results[3].Content[0].Text)
	}
	latest, err := LatestSubmissions(target.Dir, 1)
	if err != nil || len(latest) != 1 || latest["R1"].Attempt != 1 || latest["R1"].Via != "launch" {
		t.Fatalf("retry not stored: %+v %v", latest, err)
	}
}

func TestS135ToolServerRetry(t *testing.T) { TestS135ToolServerStdio(t) }

func TestS135ToolServerBound(t *testing.T) {
	a, tokenA, dataA, backend := toolFixture(t)
	b, tokenB, dataB := toolOtherSlot(t, a, dataA)
	for _, row := range []struct {
		name string
		args map[string]any
	}{
		{"other slot credential", map[string]any{"token": tokenB, "target": b, "payload": json.RawMessage(dataB)}},
		{"own credential", map[string]any{"token": tokenA, "payload": json.RawMessage(dataA)}},
		{"own target", map[string]any{"target": a, "payload": json.RawMessage(dataA)}},
	} {
		t.Run(row.name, func(t *testing.T) {
			before, err := toolStoreSnapshot(a.Dir)
			if err != nil {
				t.Fatal(err)
			}
			results := toolResults(t, ToolServer{Bound: &a, Token: tokenA, Backend: backend}, toolMessage(t, 1, row.args))
			if len(results) != 1 || !results[0].IsError {
				t.Fatal("bound argument was accepted")
			}
			after, err := toolStoreSnapshot(a.Dir)
			if err != nil || !bytes.Equal(bytes.Join(before, nil), bytes.Join(after, nil)) {
				t.Fatal("refusal changed store")
			}
		})
	}
	// A different valid credential cannot authenticate the bound target.
	results := toolResults(t, ToolServer{Bound: &a, Token: tokenB, Backend: backend}, toolMessage(t, 1, map[string]any{"payload": json.RawMessage(dataA)}))
	if !results[0].IsError {
		t.Fatal("cross-target token accepted")
	}
}

func TestS135ToolServerNoVar(t *testing.T) {
	a, _, dataA, backend := toolFixture(t)
	b, tokenB, dataB := toolOtherSlot(t, a, dataA)
	before, err := toolStoreSnapshot(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	input := toolMessage(t, 1, map[string]any{"token": tokenB, "target": b, "payload": json.RawMessage(dataB)})
	input = append(input, toolMessage(t, 2, map[string]any{"payload": json.RawMessage(dataA)})...)
	results := toolResults(t, ToolServer{Bound: &a, Backend: backend}, input)
	for _, r := range results {
		if !r.IsError || !strings.Contains(r.Content[0].Text, ToolTokenVariable) {
			t.Fatal("missing-variable refusal lost")
		}
	}
	after, err := toolStoreSnapshot(a.Dir)
	if err != nil || !bytes.Equal(bytes.Join(before, nil), bytes.Join(after, nil)) {
		t.Fatal("missing variable changed store")
	}
	marker, err := os.ReadFile(filepath.Join(a.AttemptDir, MissingToolTokenFile))
	if err != nil || !bytes.Contains(marker, []byte(ToolTokenVariable)) {
		t.Fatal("missing variable was not recorded")
	}
}

func TestS135ToolServerDecision(t *testing.T) {
	a, token, _, backend := toolFixture(t)
	before, err := toolStoreSnapshot(a.Dir)
	if err != nil {
		t.Fatal(err)
	}
	results := toolResults(t, ToolServer{Bound: &a, Token: token, Backend: backend}, toolMessage(t, 1, map[string]any{"payload": map[string]any{"kind": "decision", "answer": map[string]any{"option": "yes"}}}))
	if !results[0].IsError || !strings.Contains(results[0].Content[0].Text, "decision") {
		t.Fatal("decision accepted")
	}
	after, err := toolStoreSnapshot(a.Dir)
	if err != nil || !bytes.Equal(bytes.Join(before, nil), bytes.Join(after, nil)) {
		t.Fatal("decision changed store")
	}
}

func TestS135ToolServerUnbound(t *testing.T) {
	a, token, data, backend := toolFixture(t)
	results := toolResults(t, ToolServer{Backend: backend}, toolMessage(t, 1, map[string]any{"target": a, "token": token, "payload": json.RawMessage(data)}))
	if len(results) != 1 || results[0].IsError {
		t.Fatal("valid unbound call refused")
	}
}

func TestS135ToolServerProtocol(t *testing.T) {
	target, token, _, backend := toolFixture(t)
	input := "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\",\"params\":{\"protocolVersion\":\"2025-06-18\"}}\n" +
		"{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/list\"}\n"
	for _, bound := range []*ToolTarget{nil, &target} {
		var out bytes.Buffer
		if err := (ToolServer{Bound: bound, Token: token, Backend: backend}).Serve(strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(&out)
		var init struct {
			ID     int
			Result struct {
				ProtocolVersion string
				ServerInfo      struct{ Name string }
			}
		}
		if err := decoder.Decode(&init); err != nil || init.ID != 1 || init.Result.ProtocolVersion != "2025-06-18" || init.Result.ServerInfo.Name != "mindspec" {
			t.Fatal("initialize failed")
		}
		var list struct {
			ID     int
			Result struct {
				Tools []struct {
					Name        string
					InputSchema struct {
						Properties           map[string]json.RawMessage
						AdditionalProperties bool
					}
				}
			}
		}
		if err := decoder.Decode(&list); err != nil || list.ID != 2 || len(list.Result.Tools) != 1 || list.Result.Tools[0].Name != SubmitTool {
			t.Fatal("tool list failed")
		}
		props := list.Result.Tools[0].InputSchema.Properties
		if props["payload"] == nil || (bound != nil && (props["token"] != nil || props["target"] != nil)) || (bound == nil && (props["token"] == nil || props["target"] == nil)) {
			t.Fatal("schema does not match binding")
		}
		if decoder.More() {
			t.Fatal("notification got a reply")
		}
	}
}

func TestS135TokenPayloadRefused(t *testing.T) {
	target, token, data, backend := toolFixture(t)
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	v["rationale"] = "credential: " + token
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, payload := range [][]byte{raw, bytes.ReplaceAll(raw, []byte(token), []byte("\\u00"+fmt.Sprintf("%02x", token[0])+token[1:]))} {
		before, err := toolStoreSnapshot(target.Dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = backend.SubmitSlot(target, token, payload)
		if err == nil || !strings.Contains(err.Error(), "credential") || strings.Contains(err.Error(), token) {
			t.Fatal("credential payload was not refused safely")
		}
		after, err := toolStoreSnapshot(target.Dir)
		if err != nil || !bytes.Equal(bytes.Join(before, nil), bytes.Join(after, nil)) {
			t.Fatal("credential payload changed store")
		}
	}
}

func TestS135ToolServerDraftThenFinal(t *testing.T) {
	for _, first := range []string{"draft", "VOID"} {
		for _, verdict := range []string{"APPROVE", "REQUEST_CHANGES", "REJECT"} {
			t.Run(first+"/"+verdict, func(t *testing.T) {
				target, token, data, backend := toolFixture(t)
				var final VerdictV2
				if err := json.Unmarshal(data, &final); err != nil {
					t.Fatal(err)
				}
				final.Verdict = verdict
				if verdict == "REQUEST_CHANGES" {
					final.ConcreteChangesRequired = []ChangeRequired{{Text: "Fix the check", Basis: "hypothesis"}}
				}
				draft := final
				draft.Status = "draft"
				if first == "VOID" {
					draft.Status, draft.Verdict = "final", "VOID"
					reason := "No verdict"
					draft.VoidReason, draft.ConcreteChangesRequired = &reason, []ChangeRequired{}
				}
				draftData, err := json.Marshal(draft)
				if err != nil {
					t.Fatal(err)
				}
				finalData, err := json.Marshal(final)
				if err != nil {
					t.Fatal(err)
				}
				input := toolMessage(t, 1, map[string]any{"payload": json.RawMessage(draftData)})
				input = append(input, toolMessage(t, 2, map[string]any{"payload": json.RawMessage(finalData)})...)
				results := toolResults(t, ToolServer{Bound: &target, Token: token, Backend: backend}, input)
				if len(results) != 2 {
					t.Fatal("missing replies")
				}
				for i, r := range results {
					if r.IsError {
						t.Fatalf("call %d refused: %s", i+1, r.Content[0].Text)
					}
				}
				latest, err := LatestSubmissions(target.Dir, 1)
				if err != nil {
					t.Fatal(err)
				}
				sub := latest[target.Slot]
				if sub.Seq != 2 || sub.Status != "final" || sub.Verdict != verdict || sub.Attempt != target.Attempt {
					t.Fatalf("final not stored: %+v", sub)
				}
				events, err := SlotAttempts(target.Dir, 1)
				if err != nil {
					t.Fatal(err)
				}
				slot := events[target.Slot]
				if len(slot) != 2 || slot[1].Status != "submitted" || slot[1].Seq != 2 {
					t.Fatalf("draft ended the attempt: %+v", slot)
				}
			})
		}
	}
}

func TestS135ToolServerFinalRefusesSecond(t *testing.T) {
	for _, status := range []string{"draft", "final"} {
		t.Run(status, func(t *testing.T) {
			target, token, data, backend := toolFixture(t)
			var next VerdictV2
			if err := json.Unmarshal(data, &next); err != nil {
				t.Fatal(err)
			}
			next.Status, next.Rationale = status, "A second result"
			nextData, err := json.Marshal(next)
			if err != nil {
				t.Fatal(err)
			}
			input := toolMessage(t, 1, map[string]any{"payload": json.RawMessage(data)})
			input = append(input, toolMessage(t, 2, map[string]any{"payload": json.RawMessage(nextData)})...)
			results := toolResults(t, ToolServer{Bound: &target, Token: token, Backend: backend}, input)
			if len(results) != 2 || results[0].IsError || !results[1].IsError || !strings.Contains(results[1].Content[0].Text, "attempt has ended") {
				t.Fatalf("ended attempt accepted another call: %+v", results)
			}
			latest, err := LatestSubmissions(target.Dir, 1)
			if err != nil {
				t.Fatal(err)
			}
			if latest[target.Slot].Seq != 1 {
				t.Fatal("second call changed the result")
			}
		})
	}
}

func TestS135ToolServerEndBeforeSubmitLock(t *testing.T) {
	target, token, data, backend := toolFixture(t)
	old := submitLockHeldHook
	t.Cleanup(func() { submitLockHeldHook = old })
	submitLockHeldHook = func() {
		end := submitLaunch(1, 1, "no_result")
		raw, err := json.Marshal(end)
		if err != nil {
			t.Fatal(err)
		}
		if err := appendRecordsLocked(target.Dir, raw); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := backend.SubmitSlot(target, token, data); err == nil {
		t.Error("submission accepted after the attempt ended")
	}
	latest, err := LatestSubmissions(target.Dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if latest[target.Slot].Seq != 0 {
		t.Error("result stored after the attempt ended")
	}
	events, err := SlotAttempts(target.Dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := events[target.Slot]; len(got) != 2 || got[1].Status != "no_result" {
		t.Errorf("attempt must have one end: %+v", got)
	}
}

func TestS135ToolServerEndBeforeEndAppend(t *testing.T) {
	target, token, data, backend := toolFixture(t)
	resolve := backend.Resolve
	resolved, fired := false, false
	backend.Resolve = func(p Panel, slot RosterSlot) (SubmitResolution, error) {
		if resolved {
			t.Fatal("resolver ran twice")
		}
		resolved = true
		return resolve(p, slot)
	}
	// Submit has checked the attempt and stored the result. End the attempt
	// after Submit's last write, so only the final end append can see it.
	restore := SetDispositionLockHookForTest(func(event string, held bool) {
		if fired || event != "store-write" || !held {
			return
		}
		latest, err := LatestSubmissions(target.Dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		if latest[target.Slot].Seq != 1 {
			return
		}
		fired = true
		raw, err := json.Marshal(submitLaunch(1, 1, "no_result"))
		if err != nil {
			t.Fatal(err)
		}
		if err := appendRecordsLocked(target.Dir, raw); err != nil {
			t.Fatal(err)
		}
	})
	defer restore()
	_, err := backend.SubmitSlot(target, token, data)
	if err == nil || !strings.Contains(err.Error(), "attempt has ended") {
		t.Errorf("ended attempt needs a refusal: %v", err)
	}
	if !resolved {
		t.Fatal("resolver did not run")
	}
	if !fired {
		t.Fatal("attempt was not ended after the stored result")
	}
	latest, err := LatestSubmissions(target.Dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if sub := latest[target.Slot]; sub.Seq != 1 || sub.Attempt != target.Attempt {
		t.Fatalf("result did not reach the gap before the end append: %+v", sub)
	}
	events, err := SlotAttempts(target.Dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := events[target.Slot]; len(got) != 2 || got[1].Status != "no_result" || got[1].Attempt != target.Attempt {
		t.Errorf("attempt must have one end: %+v", got)
	}
}

func TestS135ToolServerNoVarRecovery(t *testing.T) {
	for _, row := range []struct {
		kind, step, recovery string
	}{
		{"slot", "", "set MINDSPEC_TOOL_TOKEN in the launcher environment, then repeat mindspec panel launch"},
		{"step", "trial-item.impl.a1", "run mindspec lease 'trial-item.impl.a1' --tool-binding <family> --take --reason 'Restore the submission tool'; set MINDSPEC_TOOL_TOKEN to the submission token it prints, then start the agent with the new attach entry"},
	} {
		t.Run(row.kind, func(t *testing.T) {
			target := ToolTarget{Kind: row.kind, Step: row.step}
			results := toolResults(t, ToolServer{Bound: &target}, toolMessage(t, 1, map[string]any{"payload": map[string]any{}}))
			if len(results) != 1 || !results[0].IsError || len(results[0].Content) != 1 {
				t.Fatal("missing token must refuse the call")
			}
			want := "tool server got no " + ToolTokenVariable + "\nrecovery: " + row.recovery
			if got := results[0].Content[0].Text; got != want {
				t.Fatalf("wrong %s recovery: got %q, want %q", row.kind, got, want)
			}
		})
	}
}
