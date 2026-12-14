package gitutil

import "fmt"

// ResolutionPaths lists paths changed from both merge parents. Changes carried
// unchanged from either parent are outside the resolution's review scope.
func ResolutionPaths(workdir, commit string) ([]string, error) {
	if err := rejectOptionLike(commit); err != nil {
		return nil, err
	}
	out, err := execCommand("git", gitArgs(workdir, "diff-tree", "--cc", "-r", "--no-renames", "--no-commit-id", "--name-only", "-z", commit, "--")...).Output()
	if err != nil {
		return nil, fmt.Errorf("reading merge resolution paths: %w", err)
	}
	return splitNUL(out), nil
}
