package main

import (
	"strings"
	"testing"
)

func TestS135LeaseOutputByKind(t *testing.T) {
	for _, kind := range []string{"lens", "review-slot", "decision"} {
		t.Run(kind, func(t *testing.T) {
			f, args := s135SubmitCase(t, kind)
			s135Runner(t, f)
			out, err := kernelPanelRun(t, leaseCmd, args[0], "--take", "--reason", "check output")
			if kind == "decision" {
				if err == nil || !strings.Contains(err.Error(), "identity is not an actor step") || out != "" {
					t.Fatal("decision lease must refuse without token output")
				}
				return
			}
			f.Must(err)
			lines := strings.Split(strings.TrimSpace(out), "\n")
			want := 3
			if kind == "review-slot" {
				want = 2
			}
			if len(lines) != want || lines[0] != "generation 2" || !strings.HasPrefix(lines[1], "2.") {
				t.Fatal("lease must print generation, lease token, then any submission token")
			}
			if kind == "lens" && len(lines[2]) != 64 {
				t.Fatal("submission token must be the last line")
			}
		})
	}
}
