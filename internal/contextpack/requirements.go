package contextpack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/idvalidate"
	"github.com/mrmaxsteel/mindspec/internal/idvalidate/idrender"
	"github.com/mrmaxsteel/mindspec/internal/termsafe"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

const requirementsMarker = "Requirements reference: "

type requirementsRef struct {
	Path    string `json:"path"`
	Section string `json:"section"`
	SHA256  string `json:"sha256"`
}

// RequirementsDesign stores the section identity without copying its text.
func RequirementsDesign(specDir, requirements string) string {
	if requirements == "" {
		return ""
	}
	ref := requirementsRef{Path: requirementsPath(specDir), Section: "Requirements", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(requirements)))}
	data, _ := json.Marshal(ref)
	return "## Requirements\n\n" + requirementsMarker + string(data)
}

func requirementsPath(specDir string) string {
	specDir, _ = filepath.Abs(specDir)
	tree := workspace.TreeRootForSpecDir(specDir)
	if tree == "" {
		tree = filepath.Join(specDir, "..", "..", "..")
	}
	path, _ := filepath.Rel(tree, filepath.Join(specDir, "spec.md"))
	return filepath.ToSlash(path)
}

// RequirementsAtTip reads the section from the spec branch, not the worktree.
func RequirementsAtTip(root, specID, path string) (string, error) {
	if err := idvalidate.SpecID(specID); err != nil {
		return "", err
	}
	branch, err := workspace.SpecBranch(specID)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(path) || strings.Contains(path, "\\") || strings.HasPrefix(filepath.Clean(path), "..") || !strings.HasSuffix(path, "/spec.md") {
		return "", termsafe.NewFailure("requirements reference has an invalid spec path", "repair the requirements reference before rendering the brief")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "show", "refs/heads/"+branch+":"+path)
	cmd.Dir = root
	data, err := cmd.Output()
	if err != nil {
		return "", termsafe.NewFailure("cannot read "+path+" at "+branch, "restore the spec branch and file before rendering the brief")
	}
	return ExtractSection(string(data), "Requirements"), nil
}

// ResolveRequirements expands a recorded reference only when its digest matches.
// Designs without a reference pass through without a branch read.
func ResolveRequirements(root, specID, design string) (string, error) {
	lines := strings.Split(design, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, requirementsMarker) {
			continue
		}
		var ref requirementsRef
		err := json.Unmarshal([]byte(strings.TrimPrefix(line, requirementsMarker)), &ref)
		digest, hexErr := hex.DecodeString(ref.SHA256)
		if err != nil || ref.Section != "Requirements" || hexErr != nil || len(digest) != sha256.Size {
			return "", requirementsDigestFailure(specID)
		}
		if err := idvalidate.SpecID(specID); err != nil {
			return "", err
		}
		repoRoot, err := workspace.FindRoot(root)
		if err != nil {
			return "", err
		}
		specDir, err := workspace.SpecDir(repoRoot, specID)
		if err != nil {
			return "", err
		}
		if ref.Path != requirementsPath(specDir) {
			return "", requirementsDigestFailure(specID)
		}
		section, err := RequirementsAtTip(repoRoot, specID, ref.Path)
		if err != nil {
			return "", err
		}
		if fmt.Sprintf("%x", sha256.Sum256([]byte(section))) != ref.SHA256 {
			return "", requirementsDigestFailure(specID)
		}
		lines[i] = section
	}
	return strings.Join(lines, "\n"), nil
}

func requirementsDigestFailure(specID string) error {
	return termsafe.NewFailure("requirements digest does not match the spec branch", "mindspec repair requirements-digest "+idrender.Spec(specID))
}

// RefreshRequirementsDesign removes all references and writes the current one.
func RefreshRequirementsDesign(specDir, requirements, design string) string {
	lines := []string{}
	for _, line := range strings.Split(design, "\n") {
		if !strings.HasPrefix(line, requirementsMarker) {
			lines = append(lines, line)
		}
	}
	design = strings.Join(lines, "\n")
	start, end := -1, len(lines)
	for i, line := range lines {
		if start < 0 && strings.TrimSpace(line) == "## Requirements" {
			start = i
			continue
		}
		if start >= 0 && strings.HasPrefix(line, "## ") {
			end = i
			break
		}
	}
	reference := RequirementsDesign(specDir, requirements)
	if start < 0 {
		if reference == "" {
			return design
		}
		if design == "" {
			return reference
		}
		return reference + "\n\n" + design
	}
	parts := []string{}
	if before := strings.TrimSpace(strings.Join(lines[:start], "\n")); before != "" {
		parts = append(parts, before)
	}
	if reference != "" {
		parts = append(parts, reference)
	}
	if after := strings.TrimSpace(strings.Join(lines[end:], "\n")); after != "" {
		parts = append(parts, after)
	}
	return strings.Join(parts, "\n\n")
}
