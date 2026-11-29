package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"

	"github.com/trnahnh/recap/internal/model"
)

var (
	ErrUnavailable = errors.New("git context unavailable")
	ErrInvalidRef  = errors.New("git: invalid --since ref")
)

type Context struct {
	Branch     *string
	HeadCommit string
	BaseCommit string
	Files      []File
}

type File struct {
	Path       string
	CommitHash *string
}

func (c *Context) Detached() bool {
	return c.Branch == nil
}

func (c *Context) RecordFiles() []model.RecordFile {
	files := make([]model.RecordFile, 0, len(c.Files))
	for _, f := range c.Files {
		files = append(files, model.RecordFile{FilePath: f.Path, CommitHash: f.CommitHash})
	}
	return files
}

func Detect(ctx context.Context, projectRoot, since string) (*Context, error) {
	ctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()

	project := runner{dir: projectRoot}
	repo, prefix, err := locateRepo(ctx, project)
	if err != nil {
		return nil, err
	}

	head, err := repo.line(ctx, "rev-parse", "--verify", "--quiet", "HEAD")
	if err != nil {
		if exitedWith(err, 1) {
			return nil, fmt.Errorf("%w: repository has no commits yet", ErrUnavailable)
		}
		return nil, err
	}

	branch, err := currentBranch(ctx, repo)
	if err != nil {
		return nil, err
	}

	base := head
	if since != "" {
		if base, err = resolveBase(ctx, repo, since, head); err != nil {
			return nil, err
		}
	}

	changed, err := committedChanges(ctx, project, base, head)
	if err != nil {
		return nil, err
	}
	working, err := workingTreeChanges(ctx, project, prefix)
	if err != nil {
		return nil, err
	}
	for _, path := range working {
		changed[path] = nil
	}

	return &Context{
		Branch:     branch,
		HeadCommit: head,
		BaseCommit: base,
		Files:      scopeToProject(changed, prefix),
	}, nil
}

func locateRepo(ctx context.Context, project runner) (runner, string, error) {
	out, err := project.run(ctx, "rev-parse", "--show-toplevel", "--show-prefix")
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return runner{}, "", fmt.Errorf("%w: git not found on PATH", ErrUnavailable)
		}
		var cmdErr *commandError
		if errors.As(err, &cmdErr) {
			return runner{}, "", fmt.Errorf("%w: %s", ErrUnavailable, cmdErr.firstLine())
		}
		return runner{}, "", err
	}
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	top := strings.TrimRight(lines[0], "\r")
	prefix := ""
	if len(lines) > 1 {
		prefix = strings.TrimRight(lines[1], "\r")
	}
	return runner{dir: top}, prefix, nil
}

func currentBranch(ctx context.Context, repo runner) (*string, error) {
	name, err := repo.line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		if exitedWith(err, 1) {
			return nil, nil
		}
		return nil, err
	}
	return &name, nil
}

func resolveBase(ctx context.Context, repo runner, since, head string) (string, error) {
	if strings.HasPrefix(since, "-") {
		return "", fmt.Errorf("%w %q: refs cannot start with '-'", ErrInvalidRef, since)
	}
	ref, err := repo.line(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", since+"^{commit}")
	if err != nil {
		if exitedWith(err, 1) || exitedWith(err, 128) {
			return "", fmt.Errorf("%w %q: not a commit in this repository", ErrInvalidRef, since)
		}
		return "", err
	}
	base, err := repo.line(ctx, "merge-base", ref, head)
	if err != nil {
		if exitedWith(err, 1) {
			return "", fmt.Errorf("%w %q: no common ancestor with HEAD", ErrInvalidRef, since)
		}
		return "", err
	}
	return base, nil
}

func committedChanges(ctx context.Context, project runner, base, head string) (map[string]*string, error) {
	changed := map[string]*string{}
	if base == head {
		return changed, nil
	}

	diff, err := project.run(ctx, "diff", "--name-status", "-z", "-M", "--no-ext-diff", base, head, "--", ".")
	if err != nil {
		return nil, err
	}
	paths, err := parseNameStatus(diff)
	if err != nil {
		return nil, err
	}

	log, err := project.run(ctx, "log", "-z", "-M", "--name-only", "--format=%x01%H", base+".."+head)
	if err != nil {
		return nil, err
	}
	touched := parseLastTouched(log)

	for _, path := range paths {
		commit, ok := touched[path]
		if !ok {
			commit = head
		}
		changed[path] = &commit
	}
	return changed, nil
}

func workingTreeChanges(ctx context.Context, project runner, prefix string) ([]string, error) {
	paths, err := projectStatus(ctx, project, "normal")
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if coversProjectRoot(path, prefix) {
			return projectStatus(ctx, project, "all")
		}
	}
	return paths, nil
}

func projectStatus(ctx context.Context, project runner, untracked string) ([]string, error) {
	out, err := project.run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files="+untracked, "--", ".")
	if err != nil {
		return nil, err
	}
	return parsePorcelainStatus(out)
}

func coversProjectRoot(path, prefix string) bool {
	if prefix == "" || !strings.HasSuffix(path, "/") {
		return false
	}
	_, ok := withinPrefix(prefix, path)
	return ok
}

func scopeToProject(changed map[string]*string, prefix string) []File {
	files := make([]File, 0, len(changed))
	for path, commit := range changed {
		rel, ok := withinPrefix(path, prefix)
		if !ok || rel == "" {
			continue
		}
		files = append(files, File{Path: rel, CommitHash: commit})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

func withinPrefix(path, prefix string) (string, bool) {
	if prefix == "" {
		return path, true
	}
	if len(path) < len(prefix) {
		return "", false
	}
	head := path[:len(prefix)]
	if head == prefix || (runtime.GOOS == "windows" && strings.EqualFold(head, prefix)) {
		return path[len(prefix):], true
	}
	return "", false
}
