package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/phase"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

var (
	errRepairClosingRecordMismatch   = errors.New("repair record differs from mindspec_closing")
	errRepairBranchCommitMissing     = errors.New("repair needs the current branch commit")
	errRepairEvidenceUnsupportedKind = errors.New("step kind has no repair evidence")
)

func repairable(r Record, lease LeaseRecord, valid bool) error {
	if r.Status != "closed" {
		return actorFailure("repair requires a closed step", "remove --repair and --reason, then submit with the current token and evidence")
	}
	if lease.Generation < 1 {
		return actorFailure("repair refused: step was never leased", "mindspec next-action --apply; select the current actor step and submit its result")
	}
	if valid {
		return actorFailure("repair refused: step already has a valid receipt", "remove --repair and --reason, then submit with the original token and evidence")
	}
	pin, has, err := Decode[Closing](r.Metadata, KeyClosing)
	if err != nil {
		return err
	}
	if has && (pin.Conflict != nil || pin.Generation != lease.Generation) {
		return actorFailure("repair refused: mindspec_closing has a conflict or a different generation", "mindspec next-action --apply")
	}
	return nil
}

// repairEvidence uses durable evidence only. It never runs a close-write hook.
func repairEvidence(s State, r Record) (SubmitOptions, error) {
	o := SubmitOptions{Step: r.Key(), Repair: true, Reason: "<text>"}
	lease, _, err := CurrentLease(s, r)
	if err != nil {
		return o, err
	}
	if err := repairable(r, lease, validClose(s, r)); err != nil {
		return o, err
	}
	t, _, _ := r.Tuple()
	receipt := Receipt{Kind: "passed", Generation: lease.Generation}
	switch t.Kind {
	case "review-slot":
		if hasRecord(r) {
			return o, repairRecord(s, r, receipt, t.Kind)
		}
		// A raw close before a submit leaves no stored record. The verdict
		// file at the registered path supplies it, with the submit checks.
		path, err := slotVerdictPath(s, t)
		if err != nil {
			return o, err
		}
		data, err := slotRepairRecord(s, t, path)
		if err != nil {
			return o, err
		}
		if err := slotRecordReceipted(s, r, []byte(data)); err != nil {
			return o, err
		}
		o.Artifact = path
		receipt.RecordSHA256 = recordDigest([]byte(data))
		r.Metadata = mergedMetadata(r.Metadata, Metadata(KeyRecord, data))
	case "lens", "verify", "change-judge":
		data, err := recordBytes(r)
		if err != nil {
			return o, err
		}
		receipt.RecordSHA256 = recordDigest(data)
		pin, has, err := Decode[Closing](r.Metadata, KeyClosing)
		if err != nil {
			return o, err
		}
		if has && pin.RecordSHA256 != receipt.RecordSHA256 {
			return o, errRepairClosingRecordMismatch
		}
	case "implement", "fix":
		o.Commit = rawSubject(s, r.Key())
		if o.Commit == "" {
			return o, errRepairBranchCommitMissing
		}
	default:
		return o, errRepairEvidenceUnsupportedKind
	}
	if o.Commit != "" {
		receipt, err = resolveArtifact(s, o)
		if err != nil {
			return o, err
		}
	}
	check := artifactChecks[t.Kind]
	return o, check(s, r, receipt)
}

// repairRecord checks the stored record of r as the repair evidence.
func repairRecord(s State, r Record, receipt Receipt, kind string) error {
	data, err := recordBytes(r)
	if err != nil {
		return err
	}
	if kind == "review-slot" {
		if err := slotRecordReceipted(s, r, data); err != nil {
			return err
		}
	}
	receipt.RecordSHA256 = recordDigest(data)
	check := artifactChecks[kind]
	return check(s, r, receipt)
}

func repairRun(o SubmitOptions) Run {
	argv := []string{"mindspec", "submit", o.Step, "--repair", "--reason", o.Reason}
	if o.Artifact != "" {
		argv = append(argv, "--artifact", o.Artifact)
	}
	if o.Commit != "" {
		argv = append(argv, "--commit", o.Commit)
	}
	return Run{Actor: "binary", Argv: argv}
}

// slotRecordReceipted refuses the repair of a slot when its verdict bytes
// differ from the hash that its earlier receipt or its closing pin names.
// Such bytes changed after the receipt, so only a retry can replace them.
func slotRecordReceipted(s State, r Record, data []byte) error {
	digest := recordDigest(data)
	receipt, has, err := Decode[Receipt](r.Metadata, KeyClose)
	differs := has && (err != nil || receipt.RecordSHA256 != digest)
	pin, pinned, err := Decode[Closing](r.Metadata, KeyClosing)
	differs = differs || pinned && (err != nil || pin.RecordSHA256 != digest)
	if !differs {
		return nil
	}
	recovery := "run mindspec next-action " + briefQuote(idrender.Spec(s.SpecID)) + " --apply; it opens a retry of this slot"
	if next, err := nextAttempt(r.Key()); err == nil {
		recovery = fmt.Sprintf("run mindspec next-action %s --apply; it opens the retry %s, then submit the verdict of that retry", briefQuote(idrender.Spec(s.SpecID)), next)
	}
	return termsafe.NewFailure("stored record differs from its receipt", recovery)
}

// KeyLensRepairs holds the audit history of unused lens repairs.
const KeyLensRepairs = "mindspec_lens_repairs"

// LensRepair records the reason and the digest of the record that was replaced.
type LensRepair struct {
	Reason            string    `json:"reason"`
	PriorRecordSHA256 string    `json:"prior_record_sha256"`
	At                time.Time `json:"at"`
}

// RepairLens reopens a closed lens that no panel round has used.
// Panel creation and this operation use the same phase lock.
func RepairLens(s State, step, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return termsafe.NewFailure("lens repair needs a non-empty reason", "run mindspec repair lens <step> --reason <text>")
	}
	r, tuple, err := actorRecord(s, step, false)
	if err != nil {
		return err
	}
	if tuple.Kind != "lens" {
		return termsafe.NewFailure("repair lens requires a lens step", "select a lens step, then run mindspec repair lens <step> --reason <text>")
	}
	if r.Status != "closed" {
		return termsafe.NewFailure("lens repair requires a closed step", "run "+submissionLeaseCommand(s, r))
	}
	if s.Store == nil {
		return actorFailure("operation needs a store")
	}
	text, present, err := Decode[string](r.Metadata, KeyRecord)
	if err != nil || !present {
		return termsafe.NewFailure("lens repair needs a prior record", "run mindspec next-action --spec "+briefQuote(s.SpecID)+" --apply")
	}
	history, _, err := Decode[[]LensRepair](r.Metadata, KeyLensRepairs)
	if err != nil {
		return err
	}
	audit := LensRepair{Reason: reason, PriorRecordSHA256: recordDigest([]byte(text)), At: Now().UTC()}
	metadata := mergedMetadata(r.Metadata, Metadata(KeyLensRepairs, append(history, audit)))
	// Revoke the old submission and remove all evidence that can close it again.
	// The store merges a metadata update, so each removed key is written as null.
	for _, key := range []string{KeyRecord, KeyClose, KeyClosing, KeyPending} {
		metadata[key] = nil
	}
	lease, _, err := Decode[LeaseRecord](r.Metadata, KeyLease)
	if err != nil {
		return err
	}
	// Keep the generation so a new lease cannot reuse an old launch target.
	metadata[KeyLease] = LeaseRecord{Generation: lease.Generation, Ended: "repaired"}
	if _, err := checkMetadataSize(r.Key(), metadata, "repair size"); err != nil {
		return err
	}
	if s.Store.metadataDir == "" {
		s.Store.metadataDir, err = KernelTempDir(s.Root)
		if err != nil {
			return err
		}
	}
	arg, cleanup, err := s.Store.metadataArg(r.Key(), metadata)
	if err != nil {
		return err
	}
	defer cleanup()
	roots := workspace.PanelReviewRoots(s.Root, s.SpecDir)
	gate, err := s.Store.Lookup(r.Parent)
	if err != nil {
		return err
	}
	if gate == nil {
		return termsafe.NewFailure("gate is absent", "restore the parent gate from a valid backup, then run mindspec repair lens <step> --reason <text>")
	}
	priorFence, err := json.Marshal(gate.Metadata["mindspec_lens_repair"])
	if err != nil {
		return err
	}
	fence := map[string]any{"step": r.Key(), "count": len(history) + 1, "repair": audit, "previous": recordDigest(priorFence)}
	// The lens identity fixes its round. Registrations keep the highest
	// published round of each attempt, even after Prior or panel files move.
	// A pending next-round lens is unused until that round is registered.
	if tuple.Round < 1 || tuple.Gate == "" {
		return fmt.Errorf("cannot read the lens round of %s", r.Key())
	}
	used := false
	records, err := s.Store.All()
	if err != nil {
		return err
	}
	for _, g := range records {
		t, err := kernelid.Parse(g.Key())
		if err != nil || (t.Kind != "bead-gate" && t.Kind != "final-gate") || t.Gate != tuple.Gate {
			continue
		}
		round, hasRound, err := Decode[GateRound](g.Metadata, KeyRound)
		if err != nil {
			return err
		}
		reg, registered, err := Decode[RegistrationRecord](g.Metadata, KeyRegistration)
		if err != nil {
			return err
		}
		if registered && (!hasRound || round.Round < 1 || reg.Round < 1 || reg.Round > round.Round) {
			return fmt.Errorf("cannot read the registered round of gate %s", g.Key())
		}
		if registered && reg.Round >= tuple.Round {
			used = true
		}
	}
	return phase.WithPhaseLock(s.Root, func() error {
		if err := s.Store.CheckUnchanged(r.Key(), gate.Key()); err != nil {
			return err
		}
		// Re-scan under the lock. A panel can have been created after State was read.
		regs, err := panelDirectoriesAtRoots(roots)
		if err != nil {
			return err
		}
		for _, reg := range regs {
			if reg.Err != nil {
				return reg.Err
			}
			lines, err := panel.ReadLedger(reg.Dir)
			if err != nil {
				return err
			}
			for _, line := range lines {
				var round panel.RoundRecord
				if err := json.Unmarshal(line, &round); err != nil {
					return err
				}
				if round.Record == panel.RecordRound && round.Lens == r.Key() {
					used = true
				}
			}
		}
		if used {
			return termsafe.NewFailure("lens step is used by a panel round: "+r.Key(), "run mindspec next-action --spec "+briefQuote(s.SpecID)+" --apply")
		}
		// This write invalidates a panel create prepared before this repair.
		if err := s.Store.WriteMetadata(gate.Key(), Metadata("mindspec_lens_repair", fence)); err != nil {
			return err
		}
		if _, err := s.Store.Run("update", r.ID, "--status", "open", "--if-status", "closed", "--metadata", arg); err != nil {
			return err
		}
		r.Status, r.Metadata = "open", metadata
		s.Store.Remember(r)
		return nil
	})
}
