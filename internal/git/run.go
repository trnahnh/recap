package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

var detectTimeout = 30 * time.Second

var hardeningConfig = []string{"-c", "core.fsmonitor=false"}

var repoLocalEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_PARAMETERS",
	"GIT_DIR",
	"GIT_GRAFT_FILE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_OBJECT_DIRECTORY",
	"GIT_PREFIX",
	"GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE",
	"GIT_WORK_TREE",
}

type commandError struct {
	args     []string
	exitCode int
	stderr   string
}

func (e *commandError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = fmt.Sprintf("exit status %d", e.exitCode)
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), msg)
}

func (e *commandError) firstLine() string {
	line, _, _ := strings.Cut(strings.TrimSpace(e.stderr), "\n")
	return strings.TrimSpace(line)
}

type runner struct {
	dir string
}

func (r runner) run(ctx context.Context, args ...string) ([]byte, error) {
	full := append(append(append([]string{}, hardeningConfig...), "-C", r.dir), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = gitEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, fmt.Errorf("%w: git did not respond within %s", ErrUnavailable, detectTimeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, &commandError{args: args, exitCode: exitErr.ExitCode(), stderr: stderr.String()}
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

func (r runner) line(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func gitEnv() []string {
	parent := os.Environ()
	env := make([]string, 0, len(parent)+2)
	for _, kv := range parent {
		name, _, _ := strings.Cut(kv, "=")
		if !isRepoLocalEnv(name) {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
}

func isRepoLocalEnv(name string) bool {
	for _, local := range repoLocalEnv {
		if strings.EqualFold(name, local) {
			return true
		}
	}
	return false
}

func exitedWith(err error, code int) bool {
	var cmdErr *commandError
	return errors.As(err, &cmdErr) && cmdErr.exitCode == code
}
