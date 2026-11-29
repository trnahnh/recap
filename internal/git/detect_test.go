package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	t   *testing.T
	dir string
}

func isolateGitConfig(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatalf("writing empty gitconfig: %v", err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(t.TempDir()))
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	isolateGitConfig(t)
	f := &fixture{t: t, dir: t.TempDir()}
	f.git("init", "-q", "-b", "main")
	f.git("config", "user.email", "fixture@example.invalid")
	f.git("config", "user.name", "fixture")
	f.git("config", "commit.gpgsign", "false")
	return f
}

func (f *fixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", f.dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) write(rel, content string) {
	f.t.Helper()
	path := filepath.Join(f.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatalf("writing %s: %v", rel, err)
	}
}

func (f *fixture) commitAll(msg string) string {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", msg)
	return f.git("rev-parse", "HEAD")
}

func detect(t *testing.T, root, since string) *Context {
	t.Helper()
	got, err := Detect(context.Background(), root, since)
	if err != nil {
		t.Fatalf("Detect(%q, %q): %v", root, since, err)
	}
	return got
}

func filesByPath(c *Context) map[string]*string {
	m := map[string]*string{}
	for _, f := range c.Files {
		m[f.Path] = f.CommitHash
	}
	return m
}

func assertFiles(t *testing.T, c *Context, want map[string]string) {
	t.Helper()
	got := filesByPath(c)
	if len(got) != len(want) {
		t.Fatalf("files = %v, want %v", describe(got), want)
	}
	for path, wantHash := range want {
		gotHash, ok := got[path]
		if !ok {
			t.Fatalf("missing %q in %v", path, describe(got))
		}
		switch {
		case wantHash == "" && gotHash != nil:
			t.Errorf("%s: commit = %s, want nil (uncommitted)", path, *gotHash)
		case wantHash != "" && (gotHash == nil || *gotHash != wantHash):
			t.Errorf("%s: commit = %v, want %s", path, describeHash(gotHash), wantHash)
		}
	}
}

func describe(files map[string]*string) map[string]string {
	out := map[string]string{}
	for path, hash := range files {
		out[path] = describeHash(hash)
	}
	return out
}

func describeHash(hash *string) string {
	if hash == nil {
		return "<nil>"
	}
	return *hash
}

func TestDetectDefaultsToUncommittedWorkSinceHead(t *testing.T) {
	f := newFixture(t)
	f.write(".gitignore", "*.log\n")
	f.write("committed.txt", "v1\n")
	f.write("untouched.txt", "same\n")
	head := f.commitAll("initial")

	f.write("committed.txt", "v2\n")
	f.write("staged.txt", "new\n")
	f.git("add", "staged.txt")
	f.write("loose é.txt", "u\n")
	f.write("debug.log", "ignored\n")

	got := detect(t, f.dir, "")

	if got.HeadCommit != head || got.BaseCommit != head {
		t.Fatalf("head/base = %s/%s, want both %s", got.HeadCommit, got.BaseCommit, head)
	}
	if got.Branch == nil || *got.Branch != "main" {
		t.Fatalf("branch = %v, want main", got.Branch)
	}
	assertFiles(t, got, map[string]string{
		"committed.txt": "",
		"staged.txt":    "",
		"loose é.txt":   "",
	})
}

func TestDetectSinceAttributesEachFileToItsNewestCommit(t *testing.T) {
	f := newFixture(t)
	f.write("x.txt", "x\n")
	f.write("y.txt", "y\n")
	f.write("z.txt", "z\n")
	f.write("d.txt", "d\n")
	f.write("q.txt", "q\n")
	base := f.commitAll("base")

	f.write("x.txt", "x2\n")
	f.write("y.txt", "y2\n")
	second := f.commitAll("second")

	f.write("y.txt", "y3\n")
	f.git("mv", "z.txt", "w.txt")
	f.git("rm", "-q", "d.txt")
	third := f.commitAll("third")

	f.write("q.txt", "q-dirty\n")

	got := detect(t, f.dir, base)

	if got.BaseCommit != base || got.HeadCommit != third {
		t.Fatalf("base/head = %s/%s, want %s/%s", got.BaseCommit, got.HeadCommit, base, third)
	}
	assertFiles(t, got, map[string]string{
		"x.txt": second,
		"y.txt": third,
		"w.txt": third,
		"d.txt": third,
		"q.txt": "",
	})
}

func TestDetectWorkingTreeEditOverridesCommittedHash(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "1\n")
	base := f.commitAll("base")
	f.write("a.txt", "2\n")
	f.commitAll("change")
	f.write("a.txt", "3\n")

	assertFiles(t, detect(t, f.dir, base), map[string]string{"a.txt": ""})
}

func TestDetectSinceDivergedRefUsesMergeBase(t *testing.T) {
	f := newFixture(t)
	f.write("shared.txt", "s\n")
	f.commitAll("base")

	f.git("switch", "-q", "-c", "feature")
	f.write("feature.txt", "f\n")
	featureCommit := f.commitAll("feature work")

	f.git("switch", "-q", "main")
	f.write("main-only.txt", "m\n")
	f.commitAll("main moves on")
	f.git("switch", "-q", "feature")

	got := detect(t, f.dir, "main")

	if got.Branch == nil || *got.Branch != "feature" {
		t.Fatalf("branch = %v, want feature", got.Branch)
	}
	assertFiles(t, got, map[string]string{"feature.txt": featureCommit})
}

func TestDetectScopesFilesToProjectSubdirectory(t *testing.T) {
	f := newFixture(t)
	f.write("Svc/Api/handler.go", "package api\n")
	f.write("Svc/Web/page.go", "package web\n")
	f.write("README.md", "r\n")
	f.commitAll("initial")

	f.write("Svc/Api/handler.go", "package api\n\nvar changed = true\n")
	f.write("Svc/Api/nested/new.go", "package nested\n")
	f.write("Svc/Web/page.go", "package web\n\nvar changed = true\n")
	f.write("README.md", "r2\n")

	root := filepath.Join(f.dir, "Svc", "Api")
	want := map[string]string{"handler.go": "", "nested/": ""}
	assertFiles(t, detect(t, root, ""), want)

	if runtime.GOOS == "windows" {
		assertFiles(t, detect(t, strings.ToLower(root), ""), want)
	}
}

func TestDetectDetachedHeadHasNoBranch(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	head := f.commitAll("initial")
	f.git("checkout", "-q", "--detach")

	got := detect(t, f.dir, "")

	if !got.Detached() || got.Branch != nil {
		t.Fatalf("branch = %v, want nil for detached HEAD", got.Branch)
	}
	if got.HeadCommit != head {
		t.Fatalf("head = %s, want %s", got.HeadCommit, head)
	}
}

func TestDetectUnavailable(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(t *testing.T) string
		reason string
	}{
		{
			name: "not a git repository",
			setup: func(t *testing.T) string {
				isolateGitConfig(t)
				return t.TempDir()
			},
			reason: "not a git repository",
		},
		{
			name: "repository without commits",
			setup: func(t *testing.T) string {
				f := newFixture(t)
				f.write("a.txt", "a\n")
				return f.dir
			},
			reason: "no commits yet",
		},
		{
			name: "git missing from PATH",
			setup: func(t *testing.T) string {
				t.Setenv("PATH", t.TempDir())
				return t.TempDir()
			},
			reason: "git not found on PATH",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := c.setup(t)
			got, err := Detect(context.Background(), root, "")
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("Detect err = %v, want ErrUnavailable", err)
			}
			if got != nil {
				t.Fatalf("Detect returned %+v alongside ErrUnavailable", got)
			}
			if !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("err = %q, want it to mention %q", err, c.reason)
			}
		})
	}
}

func TestDetectRejectsInvalidSince(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.commitAll("initial")

	for _, since := range []string{"no-such-ref", "--output=pwned.txt", "-h"} {
		t.Run(since, func(t *testing.T) {
			_, err := Detect(context.Background(), f.dir, since)
			if !errors.Is(err, ErrInvalidRef) {
				t.Fatalf("Detect(since=%q) err = %v, want ErrInvalidRef", since, err)
			}
			if errors.Is(err, ErrUnavailable) {
				t.Fatalf("invalid --since must be a hard error, not ErrUnavailable")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(f.dir, "pwned.txt")); err == nil {
		t.Fatal("--since value was interpreted as a git option")
	}
}

func TestDetectRejectsUnrelatedHistory(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.commitAll("initial")
	f.git("switch", "-q", "--orphan", "island")
	f.write("b.txt", "b\n")
	f.commitAll("unrelated root")

	_, err := Detect(context.Background(), f.dir, "main")
	if !errors.Is(err, ErrInvalidRef) || !strings.Contains(err.Error(), "no common ancestor") {
		t.Fatalf("err = %v, want ErrInvalidRef mentioning no common ancestor", err)
	}
}

func TestDetectCollapsesWhollyUntrackedDirectories(t *testing.T) {
	f := newFixture(t)
	f.write("src/existing.go", "package src\n")
	f.commitAll("initial")

	f.write("src/new.go", "package src\n")
	f.write("dist/app.js", "a\n")
	f.write("dist/chunks/1.js", "b\n")
	f.write("node_modules/pkg/index.js", "c\n")

	assertFiles(t, detect(t, f.dir, ""), map[string]string{
		"src/new.go":    "",
		"dist/":         "",
		"node_modules/": "",
	})
}

func TestDetectListsFilesOfAnUntrackedProjectRoot(t *testing.T) {
	f := newFixture(t)
	f.write("README.md", "r\n")
	f.commitAll("initial")

	f.write("Svc/Api/main.go", "package main\n")
	f.write("Svc/Api/deep/util.go", "package deep\n")
	f.write("Svc/Web/page.go", "package web\n")

	assertFiles(t, detect(t, filepath.Join(f.dir, "Svc", "Api"), ""), map[string]string{
		"main.go":      "",
		"deep/util.go": "",
	})
}

func TestDetectFileChangedOnlyInMergeFallsBackToHead(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.write("merge-only.txt", "m\n")
	base := f.commitAll("base")

	f.git("switch", "-q", "-c", "side")
	f.write("side.txt", "s\n")
	side := f.commitAll("side work")

	f.git("switch", "-q", "main")
	f.write("a.txt", "a2\n")
	mainCommit := f.commitAll("main work")

	f.git("merge", "-q", "--no-ff", "--no-commit", "side")
	f.write("merge-only.txt", "changed while merging\n")
	merge := f.commitAll("merge side")

	assertFiles(t, detect(t, f.dir, base), map[string]string{
		"a.txt":          mainCommit,
		"side.txt":       side,
		"merge-only.txt": merge,
	})
}

func TestDetectDoesNotRunRepoConfiguredFsmonitor(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.commitAll("initial")
	proof := filepath.ToSlash(filepath.Join(t.TempDir(), "fsmonitor-ran"))
	f.git("config", "core.fsmonitor", "echo ran > '"+proof+"'; false")
	f.write("a.txt", "dirty\n")

	detect(t, f.dir, "")

	if _, err := os.Stat(proof); err == nil {
		t.Fatal("core.fsmonitor from the repository's config was executed")
	}
}

func TestDetectIgnoresInheritedRepoEnvironment(t *testing.T) {
	target := newFixture(t)
	target.write("target.txt", "t\n")
	targetHead := target.commitAll("target")
	target.write("target.txt", "dirty\n")

	decoy := newFixture(t)
	decoy.write("decoy.txt", "d\n")
	decoy.commitAll("decoy")
	decoy.write("decoy.txt", "dirty\n")

	t.Setenv("GIT_DIR", filepath.Join(decoy.dir, ".git"))
	t.Setenv("GIT_WORK_TREE", decoy.dir)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(decoy.dir, ".git", "index"))

	got := detect(t, target.dir, "")

	if got.HeadCommit != targetHead {
		t.Fatalf("head = %s, want the target repo's %s", got.HeadCommit, targetHead)
	}
	assertFiles(t, got, map[string]string{"target.txt": ""})
}

func TestDetectTimeoutIsUnavailable(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.commitAll("initial")

	original := detectTimeout
	detectTimeout = time.Nanosecond
	t.Cleanup(func() { detectTimeout = original })

	_, err := Detect(context.Background(), f.dir, "")
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "did not respond") {
		t.Fatalf("err = %v, want ErrUnavailable mentioning the timeout", err)
	}
}

func TestDetectCancellationIsNotUnavailable(t *testing.T) {
	f := newFixture(t)
	f.write("a.txt", "a\n")
	f.commitAll("initial")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Detect(ctx, f.dir, "")
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want a cancellation error that is not ErrUnavailable", err)
	}
}

func TestRecordFilesMapsPathsAndHashes(t *testing.T) {
	hash := "abc123"
	c := &Context{Files: []File{{Path: "a.go", CommitHash: &hash}, {Path: "b.go"}}}

	got := c.RecordFiles()

	if len(got) != 2 || got[0].FilePath != "a.go" || got[0].CommitHash == nil || *got[0].CommitHash != hash {
		t.Fatalf("RecordFiles()[0] = %+v", got[0])
	}
	if got[1].FilePath != "b.go" || got[1].CommitHash != nil {
		t.Fatalf("RecordFiles()[1] = %+v", got[1])
	}
}
