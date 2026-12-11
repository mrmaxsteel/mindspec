package panel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Finding is a blocking concrete_changes_required item, never the verdict's
// reviewer-evidence findings array. SHA256 pins the full redacted text.
type Finding struct {
	ID     string `json:"finding"`
	Text   string `json:"finding_text"`
	SHA256 string `json:"finding_sha256"`
}

// FindingVerdict is the payload needed by finding-aware verbs and pass rules.
type FindingVerdict struct {
	Verdict                 string   `json:"verdict"`
	HardBlock               bool     `json:"hard_block"`
	Rationale               string   `json:"rationale"`
	ConcreteChangesRequired []string `json:"concrete_changes_required"`
}

var localFindingPath = regexp.MustCompile(`(?:/tmp/|/Users/)[^\s<>"'` + "`" + `]*`)
var findingIDPattern = regexp.MustCompile(`^ccr\[(0|[1-9][0-9]*)\]$`)

func validFindingID(id string) bool { return id == "slot" || findingIDPattern.MatchString(id) }

// RedactFindingPaths replaces each machine-local path token before storage.
// Hashing uses the full result. Callers also use this function on
// follow-up bead descriptions before comparing them with stored findings.
func RedactFindingPaths(text string) string { return localFindingPath.ReplaceAllString(text, "<path>") }

func findingHash(text []byte) string {
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// FindingIdentity hashes full redacted text before any cap. Slot lists use
// compact JSON; vetoes join the rationale and changes with newlines.
func FindingIdentity(v FindingVerdict, id string) (string, error) {
	texts := v.ConcreteChangesRequired
	list := false
	switch id {
	case "veto":
		texts = append([]string{v.Rationale}, texts...)
	case "slot":
		list = len(texts) > 0
		if !list {
			texts = []string{v.Rationale}
		}
	default:
		if !findingIDPattern.MatchString(id) {
			return "", fmt.Errorf("unknown finding id")
		}
		i, err := strconv.Atoi(id[4 : len(id)-1])
		if len(texts) == 0 {
			texts = []string{v.Rationale}
		}
		if err != nil || i >= len(texts) {
			return "", fmt.Errorf("unknown finding id")
		}
		texts = texts[i : i+1]
	}
	safe := make([]string, len(texts))
	for i, text := range texts {
		safe[i] = RedactFindingPaths(text)
	}
	if list {
		raw, err := json.Marshal(safe)
		if err != nil {
			return "", err
		}
		return findingHash(raw), nil
	}
	return findingHash([]byte(strings.Join(safe, "\n"))), nil
}

// Findings implements OQ-4. An empty REQUEST_CHANGES verdict is INVALID rather
// than an empty, vacuously discharged slot. Other recognized verdicts have no
// blocking findings. The input is a single latest-round verdict selected by
// ReadFindingVerdict (or by a caller that already selected the latest round).
func Findings(v FindingVerdict) ([]Finding, error) {
	verdict := strings.ToUpper(strings.TrimSpace(v.Verdict))
	switch verdict {
	case VerdictApprove, VerdictReject:
		return nil, nil
	case VerdictRequestChanges:
	default:
		return nil, fmt.Errorf("INVALID verdict")
	}
	texts := v.ConcreteChangesRequired
	if len(texts) == 0 {
		if strings.TrimSpace(v.Rationale) == "" {
			return nil, fmt.Errorf("INVALID REQUEST_CHANGES: empty list and rationale")
		}
		texts = []string{v.Rationale}
	}
	out := make([]Finding, len(texts))
	for i, text := range texts {
		text = RedactFindingPaths(text)
		id := "ccr[" + strconv.Itoa(i) + "]"
		identity, err := FindingIdentity(v, id)
		if err != nil {
			return nil, err
		}
		out[i] = Finding{ID: id, Text: text, SHA256: identity}
	}
	return out, nil
}

// SlotFinding pins the entire ordered list using its compact JSON encoding,
// or the redacted rationale when the list is empty. Its storage text is a readable
// list of the redacted findings. A list reorder or edit invalidates this hash.
func SlotFinding(v FindingVerdict) (Finding, error) {
	findings, err := Findings(v)
	if err != nil {
		return Finding{}, err
	}
	if len(findings) == 0 {
		return Finding{}, fmt.Errorf("slot has no REQUEST_CHANGES findings")
	}
	texts := make([]string, len(findings))
	for i, f := range findings {
		texts[i] = f.Text
	}
	identity, err := FindingIdentity(v, "slot")
	if err != nil {
		return Finding{}, err
	}
	return Finding{ID: "slot", Text: strings.Join(texts, "\n"), SHA256: identity}, nil
}

// ReadFindingVerdict refuses stale rounds and absent slots, then reads the
// precise latest-round file. An off-round discharge can never be minted here.
func ReadFindingVerdict(dir, slot string, round int) (FindingVerdict, error) {
	if slot == "" || strings.ContainsAny(slot, `/\\`) || slot == "." || slot == ".." {
		return FindingVerdict{}, fmt.Errorf("invalid slot")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return FindingVerdict{}, err
	}
	latest := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := verdictFileRE.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		n, err := strconv.Atoi(match[2])
		if err != nil {
			return FindingVerdict{}, err
		}
		if n > latest {
			latest = n
		}
	}
	if round < 1 || round != latest {
		return FindingVerdict{}, fmt.Errorf("round %d is not latest round %d", round, latest)
	}
	lines, err := ReadLedger(dir)
	if err != nil {
		return FindingVerdict{}, err
	}
	schema := 0
	for _, line := range lines {
		var event RoundRecord
		if err := json.Unmarshal(line, &event); err != nil {
			return FindingVerdict{}, err
		}
		if event.Record == RecordRound && event.Round == round {
			schema = event.VerdictSchema
		}
	}
	data, err := ReadVerdictFile(filepath.Join(dir, fmt.Sprintf("%s-round-%d.json", slot, round)), schema)
	if err != nil {
		return FindingVerdict{}, err
	}
	if schema == 2 {
		v, err := ParseStoredVerdictV2(data)
		return v.FindingVerdict(), err
	}
	var v FindingVerdict
	if err := json.Unmarshal(data, &v); err != nil {
		return FindingVerdict{}, err
	}
	if _, err := Findings(v); err != nil {
		return FindingVerdict{}, err
	}
	return v, nil
}
