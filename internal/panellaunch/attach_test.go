package panellaunch

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mrmaxsteel/mindspec/internal/panel"
)

func TestS135CodexAttachArgv(t *testing.T) {
	target := panel.ToolTarget{Kind: "slot", Slot: "R1", Round: 2, Attempt: 3}
	got := CodexAttach("/local/mindspec", "/local/repo", target)
	if len(got) != 12 {
		t.Fatal("six settings required")
	}
	want := []string{"mcp_servers.mindspec.command=", "mcp_servers.mindspec.args=", `mcp_servers.mindspec.env_vars=["MINDSPEC_TOOL_TOKEN"]`, `mcp_servers.mindspec.default_tools_approval_mode="approve"`, "sandbox_workspace_write.exclude_slash_tmp=true", "sandbox_workspace_write.exclude_tmpdir_env_var=true"}
	for i, setting := range want {
		if got[2*i] != "-c" || !strings.HasPrefix(got[2*i+1], setting) {
			t.Fatalf("missing attach setting %s", setting)
		}
	}
	var args []string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got[3], want[1])), &args); err != nil {
		t.Fatal(err)
	}
	var bound panel.ToolTarget
	if len(args) != 5 || args[0] != "tool-server" || args[1] != "--root" || args[2] != "/local/repo" || args[3] != "--target" || json.Unmarshal([]byte(args[4]), &bound) != nil || bound != target {
		t.Fatal("target not bound")
	}
	argv := AttachArgv([]string{"codex", "exec", "prompt"}, got)
	if !reflect.DeepEqual(argv[2:14], got) || argv[14] != "prompt" {
		t.Fatal("settings follow prompt")
	}
}
