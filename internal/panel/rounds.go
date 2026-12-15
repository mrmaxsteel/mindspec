package panel

import (
	"encoding/json"
	"fmt"

	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// RoundsForGate counts ledger round records across registrations for a gate.
// For bead gates, beadID identifies the work item. Other gates use spec.
// Abandonment and snapshot edits do not erase history. Launch and recovery
// records do not add rounds. Callers supply all registration directories,
// including ledger-only directories left by an interrupted create. Copies of the
// same panel round in other directories do not add rounds.
func RoundsForGate(regs []Registration, spec, gate, beadID string) (int, error) {
	count, _, err := GateRounds(regs, spec, gate, beadID)
	return count, err
}

// GateRounds returns the RoundsForGate count and the set of published round
// numbers. Round numbers can skip: a completion-check fix moves the subject
// and opens a later round without a panel for the rounds between.
func GateRounds(regs []Registration, spec, gate, beadID string) (int, map[int]bool, error) {
	switch gate {
	case "bead":
		if beadID == "" {
			return 0, nil, fmt.Errorf("a bead gate needs a work item")
		}
	case "final_review", "spec_approve", "plan_approve":
		if spec == "" {
			return 0, nil, fmt.Errorf("a lifecycle gate needs a spec")
		}
	default:
		return 0, nil, fmt.Errorf("unknown round-counter gate %q", gate)
	}
	type roundIdentity struct {
		spec, panel, gate, bead, head, digest string
		round                                 int
	}
	rounds := map[roundIdentity]string{}
	count := 0
	numbers := map[int]bool{}
	seen := map[string]bool{}
	for _, reg := range regs {
		dir := canonicalPath(reg.Dir)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		lines, err := ReadLedger(dir)
		if err != nil {
			return 0, nil, fmt.Errorf("read panel rounds in %s: %w", termsafe.Escape(dir), err)
		}
		for _, line := range lines {
			var round RoundRecord
			if err := json.Unmarshal(line, &round); err != nil {
				return 0, nil, fmt.Errorf("read panel rounds in %s: %w", termsafe.Escape(dir), err)
			}
			if round.Record != RecordRound {
				continue
			}
			bead := ""
			if round.BeadID != nil {
				bead = *round.BeadID
			}
			key := roundIdentity{round.Spec, round.Panel, round.Gate, bead, round.ReviewedHeadSHA, round.SubjectDigest, round.Round}
			if first, ok := rounds[key]; ok && first != dir {
				continue
			}
			rounds[key] = dir
			if gate == "bead" {
				if (round.Gate == "bead" || round.Gate == "") && round.BeadID != nil && *round.BeadID == beadID {
					count++
					numbers[round.Round] = true
				}
			} else if round.Spec == spec && round.Gate == gate {
				count++
				numbers[round.Round] = true
			}
		}
	}
	return count, numbers, nil
}
