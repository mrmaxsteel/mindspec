package panel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

const ToolTokenVariable = "MINDSPEC_TOOL_TOKEN" //nolint:gosec // G101: names an environment variable, not a credential
const SubmitTool = "mindspec_submit"
const MissingToolTokenFile = "tool-token-missing"

// ToolTarget is host-selected for a bound server. It contains no credential.
type ToolTarget struct {
	Kind       string `json:"kind"`
	Dir        string `json:"dir,omitempty"`
	Spec       string `json:"spec,omitempty"`
	Panel      string `json:"panel,omitempty"`
	Slot       string `json:"slot,omitempty"`
	Round      int    `json:"round,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
	AttemptDir string `json:"attempt_dir,omitempty"`
	Step       string `json:"step,omitempty"`
}

// ToolBackend keeps protocol handling separate from submission and storage.
type ToolBackend interface {
	SubmitSlot(ToolTarget, string, json.RawMessage) (any, error)
	SubmitStep(ToolTarget, string, json.RawMessage) (any, error)
}

// SlotToolBackend routes slot payloads through the regular submit validator.
// The step route stays closed until the kernel supplies its own backend.
type SlotToolBackend struct{ Resolve SubmitResolver }

func (b SlotToolBackend) SubmitSlot(t ToolTarget, token string, payload json.RawMessage) (any, error) {
	refuse := func(message string) error {
		return termsafe.NewFailure(message, "start a new slot attempt with mindspec panel launch or panel checkout --dispatch")
	}
	if t.Kind != "slot" || t.Attempt <= 0 || !layoutComponent(t.Slot) {
		return nil, refuse("invalid submission target")
	}
	reg := load(t.Dir)
	if reg.Err != nil {
		return nil, reg.Err
	}
	if reg.Panel.Abandoned || reg.Panel.Round != t.Round || filepath.Base(t.Dir) != t.Panel || (t.Spec != "" && reg.Panel.Spec != t.Spec) {
		return nil, refuse("submission target is no longer current")
	}
	var start LaunchRecord
	checkOpen := func() error {
		events, err := SlotAttempts(t.Dir, t.Round)
		if err != nil {
			return err
		}
		ended := false
		for _, event := range events[t.Slot] {
			if event.Status == "started" || event.Status == "dispatched" {
				if event.Attempt >= start.Attempt {
					start = event.LaunchRecord
				}
			} else if event.Attempt == t.Attempt {
				ended = true
			}
		}
		if start.Attempt != t.Attempt || ended || !TokenMatches(token, start.TokenSHA256) {
			return refuse("submission token is invalid or the attempt has ended")
		}
		return nil
	}
	if payloadContainsToken(payload, token) {
		return nil, refuse("payload must not contain the submission credential")
	}
	selected, err := Submit(SubmitTarget{Dir: t.Dir, Spec: t.Spec, Panel: t.Panel, Slot: t.Slot, Round: t.Round, Via: "launch", Attempt: t.Attempt, Check: checkOpen}, payload, b.Resolve)
	if err != nil || !selected.UsableFinal() {
		return selected, err
	}
	// The attempt owns this result even when Submit reuses identical bytes.
	end := start
	end.Status, end.Seq, end.CreatedAt = "submitted", selected.Seq, time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(end)
	if err != nil {
		return selected, err
	}
	return selected, AppendRecordsWithCheck(t.Dir, checkOpen, raw)
}

func payloadContainsToken(payload []byte, token string) bool {
	if token == "" {
		return false
	}
	var value any
	if json.Unmarshal(payload, &value) != nil {
		return false
	}
	var contains func(any) bool
	contains = func(v any) bool {
		switch x := v.(type) {
		case string:
			return bytes.Contains([]byte(x), []byte(token))
		case []any:
			for _, item := range x {
				if contains(item) {
					return true
				}
			}
		case map[string]any:
			for key, item := range x {
				if contains(key) || contains(item) {
					return true
				}
			}
		}
		return false
	}
	return contains(value)
}

func (b SlotToolBackend) SubmitStep(t ToolTarget, token string, payload json.RawMessage) (any, error) {
	return nil, termsafe.NewFailure("step submissions are not available through this server", "use the step's current submission route")
}

// ToolServer implements newline-delimited MCP JSON-RPC. Token is supplied only
// from the host environment when Bound is set, never from a call argument.
type ToolServer struct {
	Bound   *ToolTarget
	Token   string
	Backend ToolBackend
}

func (s ToolServer) call(raw json.RawMessage) (any, error) {
	if s.Bound != nil && s.Token == "" {
		return nil, termsafe.NewFailure("tool server got no "+ToolTokenVariable, "set "+ToolTokenVariable+" in the launcher environment, then repeat mindspec panel launch")
	}
	var params struct {
		Name string                     `json:"name"`
		Args map[string]json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, fmt.Errorf("invalid tool call")
	}
	if params.Name != SubmitTool {
		return nil, fmt.Errorf("unknown tool")
	}
	for key := range params.Args {
		if key != "payload" && key != "token" && key != "target" {
			return nil, fmt.Errorf("unknown tool argument")
		}
	}
	var target ToolTarget
	token := s.Token
	if s.Bound != nil {
		if _, ok := params.Args["token"]; ok {
			return nil, fmt.Errorf("bound calls must not carry token")
		}
		if _, ok := params.Args["target"]; ok {
			return nil, fmt.Errorf("bound calls must not carry target")
		}
		target = *s.Bound
	} else {
		if json.Unmarshal(params.Args["token"], &token) != nil || json.Unmarshal(params.Args["target"], &target) != nil {
			return nil, fmt.Errorf("unbound calls require token and target")
		}
	}
	payload := params.Args["payload"]
	var object map[string]json.RawMessage
	if len(payload) == 0 || json.Unmarshal(payload, &object) != nil || object == nil {
		return nil, fmt.Errorf("payload must be a JSON object")
	}
	var kind string
	_ = json.Unmarshal(object["kind"], &kind)
	if kind == "decision" || object["answer"] != nil || target.Kind == "decision" {
		return nil, fmt.Errorf("decision payloads require the decision command")
	}
	if s.Backend == nil {
		return nil, fmt.Errorf("submission backend is unavailable")
	}
	switch target.Kind {
	case "slot":
		return s.Backend.SubmitSlot(target, token, payload)
	case "step":
		return s.Backend.SubmitStep(target, token, payload)
	default:
		return nil, fmt.Errorf("target kind must be slot or step")
	}
}

func (s ToolServer) schema() any {
	properties := map[string]any{"payload": map[string]any{"type": "object"}}
	required := []string{"payload"}
	if s.Bound == nil {
		properties["token"] = map[string]any{"type": "string"}
		properties["target"] = map[string]any{"type": "object"}
		required = append(required, "token", "target")
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

// Serve keeps validation errors in tool results so the agent can retry.
func (s ToolServer) Serve(input io.Reader, output io.Writer) error {
	if s.Bound != nil && s.Token == "" && s.Bound.AttemptDir != "" {
		f, err := os.OpenFile(filepath.Join(s.Bound.AttemptDir, MissingToolTokenFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = io.WriteString(f, "tool server got no "+ToolTokenVariable+"\n")
			err = errorsJoinClose(f, err)
		}
		if err != nil && !os.IsExist(err) {
			return err
		}
	}
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), MaxVerdictBytes*2)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		var request struct {
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
			Version string          `json:"jsonrpc"`
		}
		response := map[string]any{"jsonrpc": "2.0", "id": nil}
		if json.Unmarshal(scanner.Bytes(), &request) != nil || request.Version != "2.0" {
			response["error"] = map[string]any{"code": -32700, "message": "invalid JSON-RPC request"}
		} else {
			if len(request.ID) == 0 || bytes.Equal(request.ID, []byte("null")) {
				continue
			}
			response["id"] = request.ID
			switch request.Method {
			case "initialize":
				var p struct {
					ProtocolVersion string `json:"protocolVersion"`
				}
				_ = json.Unmarshal(request.Params, &p)
				if p.ProtocolVersion == "" {
					p.ProtocolVersion = "2025-06-18"
				}
				response["result"] = map[string]any{"protocolVersion": p.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "mindspec", "version": "1"}}
			case "tools/list":
				response["result"] = map[string]any{"tools": []any{map[string]any{"name": SubmitTool, "description": "Submit the result for the current attempt. Fix validation errors and retry with the full payload.", "inputSchema": s.schema()}}}
			case "tools/call":
				value, err := s.call(request.Params)
				data, _ := json.Marshal(value)
				text := string(data)
				if err != nil {
					text = err.Error()
				}
				response["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}, "isError": err != nil}
			case "ping":
				response["result"] = map[string]any{}
			default:
				response["error"] = map[string]any{"code": -32601, "message": "method not found"}
			}
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func errorsJoinClose(f *os.File, err error) error {
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
