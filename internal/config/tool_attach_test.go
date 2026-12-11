package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestS135ToolAttach(t *testing.T) {
	for _, attach := range []string{"", ", tool_attach: codex", ", tool_attach: other"} {
		t.Run(attach, func(t *testing.T) {
			var warnings bytes.Buffer
			SetWarningWriter(&warnings)
			t.Cleanup(func() { SetWarningWriter(os.Stderr) })
			root := panelConfigFixture(t, "panel: {runners: [{family: local, kind: process, argv: [codex, exec], prompt: stdin"+attach+"}]}\n", "")
			cfg, err := Load(root)
			if strings.Contains(attach, "other") {
				if err == nil || !strings.Contains(err.Error(), "tool_attach") {
					t.Fatal("unknown attachment accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root); err != nil {
				t.Fatal(err)
			}
			if attach == "" {
				if strings.Count(warnings.String(), "warning:") != 1 || !strings.Contains(warnings.String(), "local") || len(cfg.Warnings) != 1 {
					t.Fatal("missing or duplicate warning")
				}
			} else if warnings.Len() != 0 {
				t.Fatal("attached runner warned")
			}
		})
	}
}

func TestS135OutputIgnored(t *testing.T) {
	for _, value := range []string{"stdout", "file", "unknown", "''", "null", "7", "[old, output]", "{old: output}"} {
		t.Run(value, func(t *testing.T) {
			var warnings bytes.Buffer
			SetWarningWriter(&warnings)
			t.Cleanup(func() { SetWarningWriter(os.Stderr) })
			root := panelConfigFixture(t, fmt.Sprintf("panel: {runners: [{family: local, kind: process, argv: [codex, exec], prompt: stdin, tool_attach: codex, output: %s}]}\n", value), "")
			if _, err := Load(root); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(root); err != nil {
				t.Fatal(err)
			}
			if strings.Count(warnings.String(), "warning:") != 1 || !strings.Contains(warnings.String(), "output") {
				t.Fatal("missing or duplicate output warning")
			}
		})
	}
}
