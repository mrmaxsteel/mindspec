package kernel

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/mrmaxsteel/mindspec/internal/phase"
)

// kernelGit is the single git entry point for kernel reads.
func kernelGit(root string, args ...string) ([]byte, error) {
	phase.ObserveOperation("git")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	if gitNamesRoot(args) {
		cmd.Env = rootQueryEnvironment(os.Environ(), runtime.GOOS)
	}
	return cmd.Output()
}
