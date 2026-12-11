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
	for _, ref := range []string{"origin/HEAD", "origin/main", "origin/master"} {
		sha, err := exec.MergeBase(branch, ref)
		if err == nil {
			return sha, nil
		}
	}
	return "", fmt.Errorf("cannot resolve the spec fork against origin/HEAD\nrecovery: restore the origin default-branch tracking ref, then rerun approval")
}
