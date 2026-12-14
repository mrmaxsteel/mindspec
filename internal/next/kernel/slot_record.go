package kernel

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mrmaxsteel/mindspec/internal/config"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/panel"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
)

// slotRecord reads the verdict file of a slot submit and returns its bytes,
// which Submit stores as the step record. The file is the verdict that the
// slot prompt names, in an attempt directory of this slot, or a file in the
// registered panel directory. When the gate has no registered panel, a file
// in a worktree of this repository is accepted. The read writes nothing.
func slotRecord(s State, t Tuple, name string) (string, error) {
	return readSlotRecord(s, t, name, false)
}

// slotRepairRecord reads a registered record with the stored limit only if
// its bytes match the latest submission. Attempt files keep the incoming limit.
func slotRepairRecord(s State, t Tuple, name string) (string, error) {
	path, err := slotVerdictPath(s, t)
	if err == nil {
		supplied, e1 := checkSuppliedPath(s.Root, name, slotRecovery(s, t))
		registered, e2 := checkSuppliedPath(s.Root, path, slotRecovery(s, t))
		if e1 == nil && e2 == nil {
			parent, err := filepath.EvalSymlinks(filepath.Dir(supplied.clean))
			if err == nil && filepath.Join(parent, filepath.Base(supplied.clean)) == registered.resolved {
				return readSlotRecord(s, t, name, true)
			}
		}
	}
	return slotRecord(s, t, name)
}

func readSlotRecord(s State, t Tuple, name string, storedRecord bool) (string, error) {
	checked, err := checkSuppliedPath(s.Root, name, slotRecovery(s, t))
	if err != nil {
		return "", pathFailure(err, "verdict file is not readable: ", slotRecovery(s, t))
	}
	if !checked.info.Mode().IsRegular() {
		return "", termsafe.NewFailure("verdict file is not a regular file", slotRecovery(s, t))
	}
	if !inSlotAttempt(s, t, checked.resolved) {
		if err := slotFileInPanel(s, t, checked.resolved); err != nil {
			return "", err
		}
	}
	var data []byte
	if storedRecord {
		data, err = panel.ReadVerdictFile(checked.resolved, 2)
	} else {
		f, openErr := os.Open(checked.resolved)
		if openErr != nil {
			return "", pathFailure(openErr, "verdict file is not readable: ", slotRecovery(s, t))
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, int64(panel.MaxVerdictBytes)+1))
	}
	if err != nil {
		return "", pathFailure(err, "verdict file is not readable: ", slotRecovery(s, t))
	}
	if !storedRecord && len(data) > panel.MaxVerdictBytes {
		return "", termsafe.NewFailure(fmt.Sprintf("verdict file is larger than %d bytes", panel.MaxVerdictBytes), "make the verdict shorter than "+strconv.Itoa(panel.MaxVerdictBytes)+" bytes. Put long evidence in a file and name its path; "+slotRecovery(s, t))
	}
	if !utf8.Valid(data) {
		return "", termsafe.NewFailure("verdict file is not valid UTF-8", slotRecovery(s, t))
	}
	return normaliseSlotVerdict(s, data, storedRecord)
}

func normaliseSlotVerdict(s State, data []byte, storedRecord bool) (string, error) {
	normalise := panel.NormaliseVerdict
	if storedRecord {
		normalise = panel.NormaliseStoredVerdict
	}
	stored, warnings, err := normalise(data, func(short string) (string, error) {
		return actorGit(s.Root, "rev-parse", "--verify", short+"^{commit}")
	})
	if err != nil {
		return "", err
	}
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, "warning: "+warning)
	}
	return string(stored), nil
}

// slotFileInPanel accepts a verdict file outside the attempt directories only
// when it is in the registered panel directory of the slot gate. A gate with
// no registered panel accepts a file in any worktree of this repository.
func slotFileInPanel(s State, t Tuple, file string) error {
	refuse := func() error {
		message := "verdict must be the slot attempt verdict or a file in its registered panel directory"
		if path, err := slotVerdictPath(s, t); err == nil {
			message += ": " + termsafe.Escape(path)
		}
		return termsafe.NewFailure(message, slotRecovery(s, t))
	}
	roots, err := repositoryRoots(s.Root)
	if err != nil {
		return err
	}
	_, registered, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
	if err != nil {
		return err
	}
	for _, root := range roots {
		top, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(top, file)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if !registered || registeredPanelArtifact(s, t.Gate, filepath.ToSlash(rel)) {
			return nil
		}
	}
	return refuse()
}

// inSlotAttempt reports whether file is directly in an attempt directory of
// the slot directory of this step.
func inSlotAttempt(s State, t Tuple, file string) bool {
	reg, has, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
	if err != nil || !has {
		return false
	}
	iso, err := config.IsolationRootFor(s.configRoot())
	if err != nil {
		return false
	}
	layout, err := panel.NewSlotLayout(s.Root, iso, s.SpecID, reg.Slug, t.Round, fmt.Sprintf("R%d", t.Slot))
	if err != nil {
		return false
	}
	dir, err := filepath.EvalSymlinks(layout.Dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(dir, file)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || parts[1] == "" || parts[1] == "." || parts[1] == ".." {
		return false
	}
	n, err := strconv.Atoi(strings.TrimPrefix(parts[0], "attempt-"))
	return err == nil && n > 0 && parts[0] == "attempt-"+strconv.Itoa(n)
}

// SlotVerdictPath is the registered verdict path of a slot in the active gate
// round: R<n>-round-<k>.json in the registered panel directory.
func SlotVerdictPath(s State, step string) (string, error) {
	t, has, err := s.Records[step].Tuple()
	if err != nil || !has || t.Kind != "review-slot" {
		return "", actorFailure("step is not a review slot", "mindspec next-action; select a review slot and rerun the command")
	}
	return slotVerdictPath(s, t)
}

func slotVerdictPath(s State, t Tuple) (string, error) {
	reg, has, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
	if err != nil {
		return "", err
	}
	if !has {
		return "", actorFailure("slot gate has no registered panel", "restore the gate registration from a valid backup, then run mindspec next-action")
	}
	dirs := registrationPaths(s, reg)
	if len(dirs) == 0 {
		return "", actorFailure("slot gate has no registered panel directory", "restore the gate registration from a valid backup, then run mindspec next-action")
	}
	dir := dirs[0]
	for _, candidate := range dirs {
		if strings.HasSuffix(candidate, "/"+reg.Slug+"/") {
			dir = candidate
			break
		}
	}
	return fmt.Sprintf("%sR%d-round-%d.json", dir, t.Slot, t.Round), nil
}

// ReceiptBytes returns the record bytes that a receipt names. The step
// metadata holds them as mindspec_record, and the receipt hash must match
// them. No reader takes the bytes from git.
func ReceiptBytes(r Record, receipt Receipt) ([]byte, error) {
	data, err := recordBytes(r)
	if err != nil {
		return nil, err
	}
	if receipt.RecordSHA256 == "" || receipt.RecordSHA256 != recordDigest(data) {
		return nil, actorFailure("receipt record_sha256 does not match mindspec_record", "restore mindspec_record and its original receipt from a valid backup, then run mindspec next-action")
	}
	return data, nil
}

// stderrLine joins the non-empty lines of git stderr with "; ", so a refusal
// shows the git cause on one readable line.
func stderrLine(stderr []byte) string {
	var parts []string
	for _, line := range strings.FieldsFunc(string(stderr), func(r rune) bool { return r == '\n' || r == '\r' }) {
		if line = strings.TrimSpace(line); line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, "; ")
}

// SlotPromptRecovery names the command that prints the verdict path and the
// submit command of a slot step.
func SlotPromptRecovery(s State, step string) string {
	t, has, err := s.Records[step].Tuple()
	if err != nil || !has || t.Kind != "review-slot" {
		return "mindspec next-action"
	}
	return slotRecovery(s, t)
}

// slotRecovery names the command that prints the verdict path and submit
// command of a slot.
func slotRecovery(s State, t Tuple) string {
	slug := "<slug>"
	if reg, has, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration); err == nil && has && reg.Slug != "" {
		slug = briefQuote(reg.Slug)
	}
	return fmt.Sprintf("mindspec panel prompt %s --slot R%d --spec %s, then write the verdict to the path it names and run the submit command it prints", slug, t.Slot, briefQuote(idrender.Spec(s.SpecID)))
}

// SlotRecords returns the stored verdict of each slot of the panel p, keyed
// by its verdict file name. A fresh clone thus tallies the votes that the bd
// store holds, with no verdict file on disk. The verdict file of a slot
// belongs to the newest attempt in its retry lineage that holds a receipted
// record, so an open or unreceipted retry keeps the record of the attempt
// before it. The receipt hash must match that record. When it does not, when
// the receipt names no hash or does not decode, or when a first attempt has
// no valid lineage, the name maps to nil: the slot is not counted and no
// disk file substitutes for the record. A verdict file that differs from its
// record does not count, so its slot gets a retry.
func SlotRecords(s State, p panel.Registration) map[string][]byte {
	out := map[string][]byte{}
	for key, r := range s.Records {
		t, has, err := r.Tuple()
		if err != nil || !has || t.Kind != "review-slot" {
			continue
		}
		reg, registered, err := Decode[RegistrationRecord](s.Records[activeGate(s, t.Gate)].Metadata, KeyRegistration)
		if err != nil || !registered || reg.Slug != p.Slug() {
			continue
		}
		name := fmt.Sprintf("R%d-round-%d.json", t.Slot, t.Round)
		root, err := SlotLineageRoot(s, key)
		if err != nil {
			// A first attempt whose lineage does not verify gives no record,
			// and its file does not count in place of one.
			if t.Attempt == 1 {
				out[name] = nil
			}
			continue
		}
		if root != key {
			continue
		}
		lineage := slotLineage(s, key)
		for i := len(lineage) - 1; i >= 0; i-- {
			attempt := lineage[i]
			if attempt.Status != "closed" {
				continue
			}
			receipt, has, err := Decode[Receipt](attempt.Metadata, KeyClose)
			if !has || err == nil && receipt.Kind == "superseded" {
				continue
			}
			// A receipt that does not decode, or names no record hash,
			// matches no record. The slot is not counted, and its file does
			// not count in place of the record.
			if err != nil {
				out[name] = nil
				break
			}
			data, err := ReceiptBytes(attempt, receipt)
			if err != nil {
				out[name] = nil
			} else {
				out[name] = data
			}
			break
		}
	}
	return out
}

// slotLineage returns the attempts of the slot lineage that starts at root,
// in order. It stops at the first attempt that is absent or whose lineage
// does not verify back to root.
func slotLineage(s State, root string) []Record {
	lineage := []Record{s.Records[root]}
	for id := root; ; {
		next, err := nextAttempt(id)
		if err != nil {
			return lineage
		}
		candidate, exists := s.Records[next]
		if !exists {
			return lineage
		}
		if verified, err := SlotLineageRoot(s, next); err != nil || verified != root {
			return lineage
		}
		lineage = append(lineage, candidate)
		id = next
	}
}

// TallyPanel tallies the panel p from the stored slot verdicts. A verdict
// file with no record counts as before; one that differs from its record,
// or whose record fails its receipt hash, does not count.
func TallyPanel(s State, p panel.Registration) (*panel.Result, error) {
	records := SlotRecords(s, p)
	if view := preparedPanelView(s, p); view != nil {
		return panel.TallyPrepared(p.Dir, records, view)
	}
	return panel.TallyRecords(p.Dir, records)
}

// PanelRecords returns the stored slot verdicts of the panel directory dir.
// A nil state or a spec that is not enrolled gives nil, so the caller reads
// the disk files only.
func PanelRecords(s *State, dir string) map[string][]byte {
	if s == nil || !s.Enrolled {
		return nil
	}
	return SlotRecords(*s, panel.Registration{Dir: dir})
}

// PanelRecordSource returns the record source of s for every panel directory.
// A nil state or a spec that is not enrolled gives nil.
func PanelRecordSource(s *State) panel.RecordSource {
	if s == nil || !s.Enrolled {
		return nil
	}
	return func(dir string) (map[string][]byte, error) { return PanelRecords(s, dir), nil }
}

// PanelTally is the one tally reader for a panel directory. On an enrolled
// spec it counts the stored slot verdicts, as TallyPanel does. Otherwise it
// is panel.Tally.
func PanelTally(s *State, dir string) (*panel.Result, error) {
	return panel.TallyRecords(dir, PanelRecords(s, dir))
}

// PanelFindingVerdict reads the counted submission of slot in round with the
// same records as PanelTally.
func PanelFindingVerdict(s *State, dir, slot string, round int) (panel.FindingVerdict, error) {
	return panel.ReadSubmittedFindingVerdictRecords(dir, slot, round, PanelRecords(s, dir))
}

func preparedPanelView(s State, p panel.Registration) *panel.PreparedSubmission {
	if s.Store == nil || s.Store.submitView == nil {
		return nil
	}
	view := s.Store.submitView
	if !samePanelDirectory(view.Dir, p.Dir) {
		return nil
	}
	name := fmt.Sprintf("%s-round-%d.json", view.Slot, view.Round)
	if !bytes.Equal(SlotRecords(s, p)[name], view.Data) {
		return nil
	}
	return view
}
