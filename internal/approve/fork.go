package approve

import (
	"fmt"

	"github.com/mrmaxsteel/mindspec/internal/executor"
	"github.com/mrmaxsteel/mindspec/internal/workspace"
)

func specForkSHA(specID string, exec executor.Executor) (string, error) {
	branch, err := workspace.SpecBranch(specID)
	if err != nil {
		return "", err
	}
	for _, ref := range []string{"origin/HEAD", "origin/main", "origin/master", "main", "master"} {
		sha, err := exec.MergeBase(branch, ref)
		if err == nil {
			return sha, nil
		}
	}
	// A repository can start on its spec branch without a default branch yet.
	// Leave the fork absent in that case. The brief uses its no-base path.
	if _, err := exec.MergeBase(branch, branch); err == nil {
		return "", nil
	}
	return "", fmt.Errorf("cannot resolve the spec fork\nrecovery: restore a default-branch ref, then rerun approval")
}
