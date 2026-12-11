package panel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const truncationMarker = " [truncated]"

var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func capVerdictText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	end := limit - len(truncationMarker)
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + truncationMarker
}

// NormaliseVerdict returns the stored verdict and warnings. It validates the
// payload, redacts prose before any cap, and resolves short commit ids.
// resolveSHA must return a unique full commit id. It is called only for short ids.
func NormaliseVerdict(data []byte, resolveSHA func(string) (string, error)) ([]byte, []string, error) {
	MarkDispositionEvent("normalise")
	v, err := ParseVerdictV2(data)
	if err != nil {
		return nil, nil, err
	}
	return normaliseVerdict(data, v, resolveSHA)
}

// NormaliseStoredVerdict checks the stored limit and schema, then applies the
// same rules as incoming verdicts. Already normal bytes stay byte-equal.
func NormaliseStoredVerdict(data []byte, resolveSHA func(string) (string, error)) ([]byte, []string, error) {
	MarkDispositionEvent("normalise")
	v, err := parseVerdictV2(data)
	if err != nil {
		return nil, nil, err
	}
	return normaliseVerdict(data, v, resolveSHA)
}

func normaliseVerdict(data []byte, v VerdictV2, resolveSHA func(string) (string, error)) ([]byte, []string, error) {
	raw, err := decodeVerdictObject(data)
	if err != nil {
		return nil, nil, err
	}
	changed := false
	m := raw.(map[string]any)
	redact := func(object map[string]any, key string) {
		if text, ok := object[key].(string); ok {
			safe := RedactFindingPaths(text)
			changed = changed || safe != text
			object[key] = safe
		}
	}
	// Identifiers keep their schema-checked values, including artifact paths.
	for _, key := range []string{"rationale", "void_reason"} {
		redact(m, key)
	}
	if findings, ok := m["findings"].([]any); ok {
		for i, entry := range findings {
			text := entry.(string)
			safe := RedactFindingPaths(text)
			changed = changed || safe != text
			findings[i] = safe
		}
	}
	for _, entry := range m["concrete_changes_required"].([]any) {
		redact(entry.(map[string]any), "text")
	}
	for _, entry := range m["commands_run"].([]any) {
		command := entry.(map[string]any)
		redact(command, "cmd")
		redact(command, "tail")
	}

	if len(v.ReviewedSHA) < 40 {
		if resolveSHA == nil {
			return nil, nil, verdictError("/reviewed_sha", "a short commit id needs a repository resolver")
		}
		full, err := resolveSHA(v.ReviewedSHA)
		if err != nil || len(full) != 40 || !strings.HasPrefix(full, v.ReviewedSHA) || !fullSHA.MatchString(full) {
			return nil, nil, verdictError("/reviewed_sha", "must resolve to one unambiguous commit; use the full commit id")
		}
		m["reviewed_sha"], changed = full, true
	}
	set := func(object map[string]any, key, value string) {
		if object[key] != value {
			object[key], changed = value, true
		}
	}
	for _, entry := range m["commands_run"].([]any) {
		command := entry.(map[string]any)
		set(command, "cmd", capVerdictText(command["cmd"].(string), 160))
		set(command, "tail", "")
	}
	if _, ok := m["inputs_read"]; ok {
		delete(m, "inputs_read")
		changed = true
	}
	if !v.HardBlock && (v.Verdict == "APPROVE" || v.Verdict == "VOID") {
		set(m, "rationale", capVerdictText(m["rationale"].(string), 500))
	}
	var warnings []string
	for i, entry := range m["concrete_changes_required"].([]any) {
		item := entry.(map[string]any)
		if _, present := item["command"]; present && item["basis"] == "traced" {
			delete(item, "command")
			changed = true
			warnings = append(warnings, fmt.Sprintf("dropped /concrete_changes_required/%d/command: traced items do not bind a command", i))
		}
	}
	if !changed {
		return data, warnings, nil
	}
	stored, err := json.Marshal(m)
	if err == nil && len(stored) > MaxStoredVerdictBytes {
		return nil, nil, verdictError("", fmt.Sprintf("stored verdict exceeds %d bytes", MaxStoredVerdictBytes))
	}
	return stored, warnings, err
}
