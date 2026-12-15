package kernel

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

// Allowance returns the pinned limit plus durable continuations for this gate.
func Allowance(s State, gate string) int {
	limit := s.Policy.RoundLimit
	tuple, err := kernelid.Parse(gate)
	if err != nil {
		return limit
	}
	for id, answer := range s.Answers() {
		t, _, _ := s.Records[id].Tuple()
		if t.Gate != tuple.Gate {
			continue
		}
		n, err := strconv.Atoi(strings.TrimPrefix(answer.Option, "continue:"))
		if strings.HasPrefix(answer.Option, "continue:") && err == nil && n > 0 && n <= int(^uint(0)>>1)-limit {
			limit += n
		}
	}
	return limit
}

// RoundsForGate includes abandoned and ledger-only registrations.
// A damaged ledger refuses the whole count, including an unrelated ledger.
func RoundsForGate(s State, gate string) (int, error) {
	count, _, err := GateRounds(s, gate)
	return count, err
}

// NextRound returns the number for a new round of the gate. It is above both
// the count of published rounds and every published round number, because a
// completion-check fix can skip a round number.
func NextRound(s State, gate string) (int, error) {
	count, numbers, err := GateRounds(s, gate)
	if err != nil {
		return 0, err
	}
	highest := count
	for n := range numbers {
		highest = max(highest, n)
	}
	return highest + 1, nil
}

// GateRounds returns the RoundsForGate count and the published round numbers.
func GateRounds(s State, gate string) (int, map[int]bool, error) {
	t, err := kernelid.Parse(gate)
	if err != nil {
		return 0, nil, err
	}
	kind := "bead"
	if t.WorkItem == "" {
		kind = "final_review"
	}
	regs := append([]panel.Registration{}, s.Panels...)
	seen := map[string]bool{}
	for _, r := range regs {
		seen[r.Dir] = true
	}
	for dir := range s.Ledgers {
		if !seen[dir] {
			regs = append(regs, panel.Registration{Dir: dir})
		}
	}
	return panel.GateRounds(regs, s.SpecID, kind, t.WorkItem)
}

func panelDirectories(root, specDir string) ([]panel.Registration, error) {
	return panelDirectoriesAtRoots(workspace.PanelReviewRoots(root, specDir))
}

func panelDirectoriesAtRoots(roots []string) ([]panel.Registration, error) {
	regs := panel.Scan(roots...)
	seen := map[string]bool{}
	for _, r := range regs {
		seen[r.Dir] = true
	}
	for _, base := range roots {
		for _, segment := range []string{"review", "reviews"} {
			paths, err := filepath.Glob(filepath.Join(base, segment, "*", "dispositions.jsonl"))
			if err != nil {
				return nil, fmt.Errorf("find panel ledgers: %w", err)
			}
			for _, path := range paths {
				dir := filepath.Dir(path)
				if !seen[dir] {
					regs = append(regs, panel.Registration{Dir: dir})
					seen[dir] = true
				}
			}
		}
	}
	sort.Slice(regs, func(i, j int) bool { return regs[i].Dir < regs[j].Dir })
	return regs, nil
}
