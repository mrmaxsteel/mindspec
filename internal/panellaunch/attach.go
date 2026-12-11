package panellaunch

import (
	"encoding/json"
	"strconv"

	"github.com/mrmaxsteel/mindspec/internal/panel"
)

// CodexAttach returns the host-bound stdio server settings, without a token.
func CodexAttach(executable, root string, target panel.ToolTarget) []string {
	raw, _ := json.Marshal(target)
	args, _ := json.Marshal([]string{"tool-server", "--root", root, "--target", string(raw)})
	settings := []string{
		"mcp_servers.mindspec.command=" + strconv.Quote(executable),
		"mcp_servers.mindspec.args=" + string(args),
		`mcp_servers.mindspec.env_vars=["MINDSPEC_TOOL_TOKEN"]`,
		`mcp_servers.mindspec.default_tools_approval_mode="approve"`,
		"sandbox_workspace_write.exclude_slash_tmp=true",
		"sandbox_workspace_write.exclude_tmpdir_env_var=true",
	}
	var out []string
	for _, setting := range settings {
		out = append(out, "-c", setting)
	}
	return out
}

// AttachArgv inserts settings before the prompt or other positional arguments.
func AttachArgv(argv, attach []string) []string {
	if len(argv) == 0 {
		return nil
	}
	at := 1
	if len(argv) > 1 && argv[1] == "exec" {
		at = 2
	}
	out := append([]string{}, argv[:at]...)
	out = append(out, attach...)
	return append(out, argv[at:]...)
}
