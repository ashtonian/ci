package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// gitWaitDelay bounds the wait for a stopped git's own children to let go of
// its output.
const gitWaitDelay = 5 * time.Second

// forgetCallersRepository unsets the variables that name a repository to git
// ahead of the directory it runs in, as a git hook's do. It changes the
// process's own environment, which is what zip.CreateFromVCS gives the git
// commands it runs.
func forgetCallersRepository() error {
	for _, name := range []string{
		"GIT_DIR",
		"GIT_COMMON_DIR",
		"GIT_WORK_TREE",
		"GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	} {
		err := os.Unsetenv(name)
		if err != nil {
			return err
		}
	}
	return nil
}

// A repository is a directory git runs in, each command within timeout.
type repository struct {
	dir     string
	timeout time.Duration
}

// git is the output of one git command. Its error holds the *exec.ExitError
// of a command that failed, and the context's error for one that was stopped.
func (r repository) git(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.dir
	cmd.WaitDelay = gitWaitDelay
	// Git's non-repository diagnostic distinguishes source exports from real
	// failures. Keep that diagnostic independent of the invoking user's locale.
	// Naming a commit a partial clone lacks must fail, not fetch it.
	cmd.Env = append(os.Environ(), "LC_ALL=C", "GIT_NO_LAZY_FETCH=1")
	out, err := cmd.Output()
	if err == nil {
		return out, nil
	}
	stopped := ctx.Err()
	if stopped != nil {
		err = fmt.Errorf("git %s, given %s: %w", args[0], r.timeout, stopped)
		return nil, err
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if ok {
		diagnostic := strings.TrimSpace(string(exit.Stderr))
		err = fmt.Errorf("git %s: %w: %s", args[0], err, diagnostic)
		return nil, err
	}
	err = fmt.Errorf("git %s: %w", args[0], err)
	return nil, err
}

// gitLine is the output of a git command that prints one line.
func (r repository) gitLine(ctx context.Context, args ...string) (string, error) {
	out, err := r.git(ctx, args...)
	if err != nil {
		return "", err
	}
	line := strings.TrimSuffix(string(out), "\n")
	return line, nil
}
