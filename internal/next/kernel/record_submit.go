package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/mrmaxsteel/mindspec/internal/bead"
	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/next/kernel/kernelid"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// CloseWriteHook builds the writes of a validated record before any close write.
// The returned writes are size-checked together with the stored bytes and receipt.
type CloseWriteHook func(State, Record, Receipt) ([]Write, error)

var closeWriteHooks = map[string]CloseWriteHook{}

func RegisterCloseWriteHook(kind string, hook CloseWriteHook) error {
	if !recordKind(kind) || hook == nil {
		return fmt.Errorf("invalid close-write hook")
	}
	if _, exists := closeWriteHooks[kind]; exists {
		return fmt.Errorf("duplicate close-write hook %q", kind)
	}
	closeWriteHooks[kind] = hook
	return nil
}

// ReplaceCloseWriteHookForTest installs a hook and returns its restoration function.
// Tests that use it must not run in parallel.
func ReplaceCloseWriteHookForTest(kind string, hook CloseWriteHook) func() {
	old, exists := closeWriteHooks[kind]
	closeWriteHooks[kind] = hook
	return func() {
		if exists {
			closeWriteHooks[kind] = old
		} else {
			delete(closeWriteHooks, kind)
		}
	}
}

const correctedRecordRecovery = "correct the record, then run mindspec submit <step> --token <token> --record <file>"

func strictRecord[T any](data []byte) (T, error) {
	var value T
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return value, pathFailure(err, "invalid record: ", correctedRecordRecovery)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return value, actorFailure("invalid record: expected one JSON value", correctedRecordRecovery)
	}
	return value, nil
}

func readRecordFile(s State, step, name string) (string, error) {
	checked, err := checkSuppliedPath(s.Root, name, recordPathRecovery)
	if err != nil {
		return "", recordPathFailure(err)
	}
	info := checked.info
	if !info.Mode().IsRegular() {
		return "", recordPathFailure(fmt.Errorf("record is not a regular file"))
	}
	roots, err := repositoryRoots(s.Root)
	if err != nil {
		return "", recordPathFailure(err)
	}
	for _, root := range roots {
		for _, path := range []string{checked.clean, checked.resolved} {
			inside, err := insidePath(root, path)
			if err != nil {
				return "", recordPathFailure(err)
			}
			if inside {
				return "", recordPathFailure(fmt.Errorf("record path must be outside every worktree of this repository"))
			}
		}
	}
	if info.Size() > MetadataLimit {
		return "", recordSizeFailure(step, info.Size())
	}
	return readCheckedRecord(step, checked.resolved, info)
}

func readCheckedRecord(step, name string, checked os.FileInfo) (string, error) {
	f, err := openRecord(name)
	if err != nil {
		return "", recordPathFailure(fmt.Errorf("record is unreadable: %w", err))
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", recordPathFailure(err)
	}
	if !opened.Mode().IsRegular() {
		return "", recordPathFailure(fmt.Errorf("opened record is not a regular file"))
	}
	if !os.SameFile(checked, opened) {
		return "", termsafe.NewFailure("record changed after its path was checked", "rerun the submit with a record file that is not being changed")
	}
	return readRecordBytes(step, f)
}

func recordPathFailure(err error) error {
	return pathFailure(err, "", recordPathRecovery)
}

const recordPathRecovery = "give --record an existing readable regular file outside every worktree of this repository without .. segments"

func recordSizeFailure(step string, size int64) error {
	tuple, _ := kernelid.Parse(step)
	return metadataSizeFailure(tuple.Gate, step, KeyRecord, size, "record size")
}

// readRecordBytes also bounds a file that grows after the size check.
func readRecordBytes(step string, reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MetadataLimit+1))
	if err != nil {
		return "", recordPathFailure(err)
	}
	if len(data) > MetadataLimit {
		return "", recordSizeFailure(step, int64(len(data)))
	}
	if !utf8.Valid(data) {
		return "", actorFailure("record must be valid UTF-8", correctedRecordRecovery)
	}
	return string(data), nil
}

// hasRecord reports whether the step metadata holds mindspec_record.
func hasRecord(r Record) bool {
	value, has := r.Metadata[KeyRecord]
	return has && value != nil
}

func recordBytes(r Record) ([]byte, error) {
	text, present, err := Decode[string](r.Metadata, KeyRecord)
	if err != nil || !present {
		return nil, actorFailure("mindspec_record is absent or invalid", "restore mindspec_record from a valid backup, then run mindspec next-action")
	}
	return []byte(text), nil
}

func checkLens(s State, r Record, _ Receipt) (err error) {
	round, err := activeActorRound(s, r)
	if err != nil {
		return err
	}
	t, _, _ := r.Tuple()
	gateKind := "bead"
	if t.WorkItem == "" {
		gateKind = "final_review"
	}
	cfg, err := config.Load(s.configRoot())
	if err != nil {
		return pathFailure(err, "cannot resolve lens roster: ", "correct the panel reviewer configuration and retry")
	}
	roster, err := RoundReviewerSlots(cfg, gateKind, round)
	if err != nil {
		return err
	}
	slots := make([]string, len(roster))
	expected, adversary := map[string]bool{}, map[string]bool{}
	for i, slot := range roster {
		slots[i] = slot.Slot
		if slot.Lens == "adversarial" {
			adversary[slot.Slot] = true
		} else {
			expected[slot.Slot] = true
		}
	}
	defer func() {
		if err != nil {
			err = termsafe.PrefixFailure(err, "lens record for slots "+strings.Join(slots, ", ")+": ")
		}
	}()
	data, err := recordBytes(r)
	if err != nil {
		return err
	}
	lens, err := strictRecord[LensRecord](data)
	if err != nil {
		return err
	}
	if lens.Step != r.Key() || lens.Lenses == nil {
		return actorFailure("lens record needs its step and lenses", correctedRecordRecovery)
	}
	// Name every bad entry in one refusal, in record order, then the missing slots in roster order.
	var bad []string
	seen := map[string]bool{}
	for _, entry := range lens.Lenses {
		switch {
		case adversary[entry.Slot]:
			bad = append(bad, "adversary slot "+entry.Slot+" takes no lens")
		case !expected[entry.Slot]:
			bad = append(bad, "extra slot lens "+entry.Slot)
		case seen[entry.Slot]:
			bad = append(bad, "repeated slot lens "+entry.Slot)
		case strings.TrimSpace(entry.Lens) == "":
			bad = append(bad, "empty slot lens "+entry.Slot)
		}
		seen[entry.Slot] = true
	}
	for _, slot := range slots {
		if expected[slot] && !seen[slot] {
			bad = append(bad, "missing slot "+slot)
		}
	}
	if len(bad) > 0 {
		return termsafe.NewFailure(strings.Join(bad, "; "), lensRecordRecovery)
	}
	return nil
}

// lensRecordRecovery names the fix of a lens record that misses, repeats or
// adds a slot.
const lensRecordRecovery = "in the lens record, give one non-empty lens to each slot that the message names as missing or empty, remove each extra entry, each second entry for one slot and each adversary entry, then run the same submit command again"

// verifyGroundRecovery names the grounds that a refuted verify return accepts.
const verifyGroundRecovery = "set ground of the refuted return to disproven, not-load-bearing or out_of_acceptance_scope in the verify record, then run the same submit command again"

func checkVerify(s State, r Record, _ Receipt) error {
	data, err := recordBytes(r)
	if err != nil {
		return err
	}
	v, err := strictRecord[VerifyRecord](data)
	if err != nil {
		return err
	}
	subject, _, err := Decode[Subject](r.Metadata, KeySubject)
	if err != nil {
		return err
	}
	if v.Step != r.Key() || v.Subject != subject.Commit || len(v.Returns) == 0 {
		return actorFailure("verify record needs its step, subject and returns", correctedRecordRecovery)
	}
	if _, err := activeActorRound(s, r); err != nil {
		return err
	}
	findings, present, err := Decode[[]Finding](r.Metadata, KeyFindings)
	if err != nil {
		return err
	}
	if !present || len(findings) == 0 {
		return actorFailure("verify step has no mindspec_findings", "restore mindspec_findings from a valid backup, then run mindspec next-action")
	}
	identity := func(slot string, round int, finding, sha string) string {
		return fmt.Sprintf("%s/%d/%s/%s", slot, round, finding, sha)
	}
	expected := map[string]Finding{}
	for _, f := range findings {
		expected[identity(f.Slot, f.Round, f.Finding, f.FindingSHA256)] = f
	}
	seen := map[string]bool{}
	for _, ret := range v.Returns {
		if ret.Slot == "" || ret.Round < 1 || ret.Finding == "" || ret.FindingSHA256 == "" {
			return actorFailure("verify return needs a finding identity", correctedRecordRecovery)
		}
		key := identity(ret.Slot, ret.Round, ret.Finding, ret.FindingSHA256)
		finding, ok := expected[key]
		if !ok || seen[key] {
			return actorFailure("verify record has an unknown or repeated finding: "+key, correctedRecordRecovery)
		}
		seen[key] = true
		switch ret.Return {
		case "reproduced":
		case "refuted":
			if ret.Ground != "disproven" && ret.Ground != "not-load-bearing" && ret.Ground != "out_of_acceptance_scope" {
				return termsafe.NewFailure("refuted finding needs a valid ground: disproven, not-load-bearing or out_of_acceptance_scope", verifyGroundRecovery)
			}
			if ret.Ground == "out_of_acceptance_scope" && !verifyAcceptanceExists(s, ret.AC) {
				return actorFailure("out_of_acceptance_scope needs ac that names an acceptance criterion in the owning spec", correctedRecordRecovery)
			}
			if strings.TrimSpace(ret.Reason) == "" || !recordEvidenceResolves(s.Root, ret.Evidence) {
				return actorFailure("refuted finding needs reason and resolving evidence", correctedRecordRecovery)
			}
		case "deferred":
			if ret.Finding == "veto" {
				return actorFailure("a veto cannot be deferred", correctedRecordRecovery)
			}
			if strings.TrimSpace(ret.Reason) == "" || ret.Target == "" {
				return actorFailure("deferred finding needs reason and target", correctedRecordRecovery)
			}
			t, _, _ := r.Tuple()
			if err := bead.CheckDeferral(ret.Target, s.Epic, t.WorkItem, []string{finding.Text}, panel.RedactFindingPaths); err != nil {
				var requirements *bead.DeferralRequirementsError
				if errors.As(err, &requirements) {
					return termsafe.NewLinesFailure(err, requirements.MessageLines(), requirements.Recovery)
				}
				return pathFailure(err, "", "mindspec next-action")
			}
		default:
			return actorFailure("verify return must be reproduced, refuted or deferred", correctedRecordRecovery)
		}
	}
	for key := range expected {
		if !seen[key] {
			return actorFailure("verify record is missing finding: "+key, correctedRecordRecovery)
		}
	}
	return nil
}

func verifyAcceptanceExists(s State, ac string) bool {
	if !regexp.MustCompile(`^AC-[0-9]+$`).MatchString(ac) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(s.SpecDir, "spec.md"))
	return err == nil && regexp.MustCompile(`\b`+regexp.QuoteMeta(ac)+`\b`).Match(data)
}

func recordEvidenceResolves(root, evidence string) bool {
	if u, err := url.Parse(evidence); err == nil && u.Scheme == "https" && u.Host != "" {
		return true
	}
	if evidence == "" {
		return false
	}
	if checked, err := checkSuppliedPath(root, evidence, "give an existing readable evidence path without .. segments"); err == nil {
		if inside, err := insidePath(root, checked.resolved); err == nil && inside {
			return true
		}
	}
	if strings.HasPrefix(evidence, "-") {
		return false
	}
	_, err := actorGit(root, "cat-file", "-e", evidence+"^{commit}")
	return err == nil
}

// recordCloseWrites runs only for an attempt that has no valid receipt.
func recordCloseWrites(s State, r Record, receipt Receipt, pending map[string]any) (Receipt, error) {
	t, _, _ := r.Tuple()
	if t.Kind == "verify" {
		pin, has, err := Decode[Closing](r.Metadata, KeyClosing)
		if err != nil {
			return receipt, err
		}
		if has && pin.Conflict != nil {
			return receipt, actorFailure("mindspec_closing has a conflict", "mindspec next-action --apply")
		}
		if has {
			receipt.At = pin.At.UTC().Format(timeLayout)
		} else {
			receipt.At = s.At.UTC().Format(timeLayout)
		}
	}
	writes := []Write{{Kind: "metadata", ID: r.Key(), Metadata: Metadata(KeyRecord, r.Metadata[KeyRecord])}}
	if hook := closeWriteHooks[t.Kind]; hook != nil {
		more, err := hook(s, r, receipt)
		if err != nil {
			return receipt, err
		}
		writes = append(writes, more...)
	}
	// Project all writes first so an oversized later write cannot leave a pin.
	projected := s.Clone()
	for _, w := range writes {
		if w.Kind == "panel" && w.Panel != nil {
			if info, err := os.Stat(w.Panel.Dir); err != nil && !os.IsNotExist(err) || err == nil && !info.IsDir() {
				return receipt, pathFailure(fmt.Errorf("panel directory is unavailable"), "cannot append verify dispositions: ", "restore the panel ledger, then retry submit")
			}
			if info, err := os.Stat(filepath.Join(w.Panel.Dir, panel.FileName)); err != nil && !os.IsNotExist(err) || err == nil && info.IsDir() {
				return receipt, pathFailure(fmt.Errorf("panel snapshot is unavailable"), "cannot write verify panel snapshot: ", "restore the panel directory, then retry submit")
			}
			data, err := json.MarshalIndent(w.Panel.Snapshot, "", "  ")
			if err != nil {
				return receipt, pathFailure(err, "cannot encode verify panel snapshot: ", "correct the verify record and retry submit")
			}
			if len(data)+1 > MetadataLimit {
				return receipt, metadataSizeFailure(t.Gate, r.Key(), "panel.json", int64(len(data)+1), "panel snapshot size")
			}
			if _, err := CheckMetadataSize(r.Key(), Metadata("panel.json", w.Panel.Snapshot)); err != nil {
				return receipt, err
			}
			for _, record := range w.Panel.Records {
				if err := panel.Validate(record); err != nil {
					return receipt, pathFailure(err, "invalid verify disposition: ", "correct the verify record and retry submit")
				}
				if err := panel.HygienePredicate(record); err != nil {
					return receipt, pathFailure(err, "invalid verify disposition: ", "correct the verify record and retry submit")
				}
			}
			continue
		}
		if w.Kind != "metadata" {
			return receipt, actorFailure("record close hook must return metadata or panel writes", "correct the record close hook, then run the submit command again")
		}
		if err := overlay(&projected, w); err != nil {
			return receipt, err
		}
		if _, err := CheckMetadataSize(w.ID, projected.Records[w.ID].Metadata); err != nil {
			return receipt, err
		}
	}
	final := mergedMetadata(mergedMetadata(projected.Records[r.Key()].Metadata, pending), Metadata(KeyClose, receipt))
	if err := ValidReceipt(s.Root, receipt, final); err != nil {
		return receipt, err
	}
	if t.Kind == "verify" {
		pin, has, err := Decode[Closing](r.Metadata, KeyClosing)
		if err != nil {
			return receipt, err
		}
		if !has {
			pin = Closing{Generation: receipt.Generation, RecordSHA256: receipt.RecordSHA256, At: s.At.UTC()}
		}
		final[KeyClosing] = pin
		if _, err := CheckMetadataSize(r.Key(), final); err != nil {
			return receipt, err
		}
		if has && (pin.Generation != receipt.Generation || pin.RecordSHA256 != receipt.RecordSHA256) {
			pin.Conflict = &ClosingIdentity{Generation: receipt.Generation, RecordSHA256: receipt.RecordSHA256}
			if err := s.Store.WriteMetadata(r.Key(), Metadata(KeyClosing, pin)); err != nil {
				return receipt, err
			}
			return receipt, actorFailure("mindspec_closing differs from this submission", "mindspec next-action --apply")
		}
		if !has {
			if err := s.Store.WriteMetadata(r.Key(), Metadata(KeyClosing, pin)); err != nil {
				return receipt, err
			}
		}
	} else if _, err := CheckMetadataSize(r.Key(), final); err != nil {
		return receipt, err
	}
	for _, w := range writes {
		if err := applyWrite(s.Store, w); err != nil {
			return receipt, err
		}
	}
	return receipt, nil
}

const timeLayout = "2006-01-02T15:04:05.999999999Z07:00"

func checkClosingConflict(s State, r Record) error {
	t, _, _ := r.Tuple()
	if t.Kind != "verify" {
		return nil
	}
	fresh, err := s.Store.Lookup(r.Key())
	if err != nil {
		return err
	}
	if fresh == nil {
		return actorFailure("mindspec_closing step is absent", "restore the step from a valid backup, then run the submit command again")
	}
	pin, _, err := Decode[Closing](fresh.Metadata, KeyClosing)
	if err != nil {
		return err
	}
	if pin.Conflict != nil {
		return actorFailure("mindspec_closing has a conflict", "mindspec next-action --apply")
	}
	return nil
}
