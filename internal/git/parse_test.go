package git

import (
	"reflect"
	"testing"
)

func TestParseNameStatusTakesNewPathForRenamesAndCopies(t *testing.T) {
	out := []byte("D\x00gone.txt\x00M\x00kept.txt\x00R100\x00old.txt\x00new.txt\x00C075\x00src.txt\x00copy.txt\x00")
	got, err := parseNameStatus(out)
	if err != nil {
		t.Fatalf("parseNameStatus: %v", err)
	}
	want := []string{"gone.txt", "kept.txt", "new.txt", "copy.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestParseNameStatusRejectsTruncatedRename(t *testing.T) {
	if _, err := parseNameStatus([]byte("R100\x00old.txt\x00")); err == nil {
		t.Fatal("expected an error for a rename entry missing its new path")
	}
}

func TestParseNameStatusEmpty(t *testing.T) {
	got, err := parseNameStatus(nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("parseNameStatus(nil) = %v, %v; want empty, nil", got, err)
	}
}

func TestParseLastTouchedKeepsNewestCommitPerPath(t *testing.T) {
	out := []byte("\x01newer\x00\nshared.txt\x00only-new.txt\x00\x01older\x00\nshared.txt\x00only-old.txt\x00")
	got := parseLastTouched(out)
	want := map[string]string{
		"shared.txt":   "newer",
		"only-new.txt": "newer",
		"only-old.txt": "older",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("touched = %v, want %v", got, want)
	}
}

func TestParseLastTouchedSkipsCommitsWithoutFiles(t *testing.T) {
	out := []byte("\x01empty\x00\x01real\x00\nfile.txt\x00")
	got := parseLastTouched(out)
	want := map[string]string{"file.txt": "real"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("touched = %v, want %v", got, want)
	}
}

func TestParsePorcelainStatusSkipsOriginalPathOfRenames(t *testing.T) {
	out := []byte("R  new.txt\x00old.txt\x00 M changed.txt\x00A  added.txt\x00?? un tracked.txt\x00 D removed.txt\x00")
	got, err := parsePorcelainStatus(out)
	if err != nil {
		t.Fatalf("parsePorcelainStatus: %v", err)
	}
	want := []string{"new.txt", "changed.txt", "added.txt", "un tracked.txt", "removed.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
}

func TestParsePorcelainStatusRejectsMalformedEntry(t *testing.T) {
	if _, err := parsePorcelainStatus([]byte("XYpath\x00")); err == nil {
		t.Fatal("expected an error for an entry without the status separator")
	}
}

func TestWithinPrefix(t *testing.T) {
	cases := []struct {
		path, prefix, rel string
		ok                bool
	}{
		{"a/b.txt", "", "a/b.txt", true},
		{"pkg/a/x.go", "pkg/a/", "x.go", true},
		{"pkg/ab/x.go", "pkg/a/", "", false},
		{"pkg/b/y.go", "pkg/a/", "", false},
		{"pkg", "pkg/a/", "", false},
	}
	for _, c := range cases {
		rel, ok := withinPrefix(c.path, c.prefix)
		if rel != c.rel || ok != c.ok {
			t.Errorf("withinPrefix(%q, %q) = %q, %v; want %q, %v", c.path, c.prefix, rel, ok, c.rel, c.ok)
		}
	}
}
