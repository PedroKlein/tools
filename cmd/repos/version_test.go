package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReposResolveAt(t *testing.T) {
	root, repoDir, firstCommit := versionTestRepo(t)

	tests := []struct {
		name        string
		at          string
		wantVersion string
		wantCode    string
	}{
		{name: "tag without its v", at: "1.0.0", wantVersion: "v1.0.0", wantCode: "one"},
		{name: "tag", at: "v2.0.0", wantVersion: "v2.0.0", wantCode: "two"},
		{name: "tag made after the clone", at: "ui@3.0.0", wantVersion: "ui@3.0.0", wantCode: "three"},
		{name: "commit", at: firstCommit, wantVersion: firstCommit, wantCode: "one"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for range 2 {
				var got ResolveResult

				out, err := reposCommand(t, root, os.Getenv("PATH"), "--json", "resolve", "example.com/owner/lib", "--at", tt.at).Output()
				if err != nil {
					t.Fatalf("repos resolve --at %s: %v\n%s", tt.at, err, out)
				}

				if err = json.Unmarshal(out, &got); err != nil {
					t.Fatal(err)
				}

				if want := filepath.Join(repoDir, "@"+tt.wantVersion); got.Worktree != want || got.Version != tt.wantVersion {
					t.Fatalf("worktree, version = %q, %q, want %q, %q", got.Worktree, got.Version, want, tt.wantVersion)
				}

				code, err := os.ReadFile(filepath.Join(got.Worktree, "code.txt"))
				if err != nil {
					t.Fatal(err)
				}

				if string(code) != tt.wantCode {
					t.Fatalf("code = %q, want %q", code, tt.wantCode)
				}
			}
		})
	}
}

func TestReposResolveAtUnknownVersion(t *testing.T) {
	root, _, _ := versionTestRepo(t)

	tests := []struct {
		at, want string
	}{
		{at: "3.0.0", want: `has no tag or commit "3.0.0"; tags like it: ui@3.0.0`},
		{at: "9.9.9", want: `has no tag or commit "9.9.9"`},
	}

	for _, tt := range tests {
		out, err := reposCommand(t, root, os.Getenv("PATH"), "resolve", "example.com/owner/lib", "--at", tt.at).CombinedOutput()
		if err == nil || !strings.Contains(string(out), tt.want) {
			t.Errorf("--at %s: err = %v, output = %q, want %q", tt.at, err, out, tt.want)
		}
	}
}

// versionTestRepo is a managed clone of a repo with v1.0.0 and v2.0.0, whose
// origin got ui@3.0.0 later. It answers the root, the repo's folder and the
// commit of v1.0.0.
func versionTestRepo(t *testing.T) (root, repoDir, firstCommit string) {
	t.Helper()

	origin := t.TempDir()
	root = t.TempDir()
	repoDir = filepath.Join(root, "example.com", "owner", "lib")

	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		cmd.Dir = dir

		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}

		return strings.TrimSpace(string(out))
	}

	release := func(code, tag string) {
		if err := os.WriteFile(filepath.Join(origin, "code.txt"), []byte(code), 0o600); err != nil {
			t.Fatal(err)
		}

		git(origin, "add", ".")
		git(origin, "commit", "-m", tag)
		git(origin, "tag", tag)
	}

	git(origin, "init", "-b", "main")
	release("one", "v1.0.0")
	release("two", "v2.0.0")

	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		t.Fatal(err)
	}

	git(repoDir, "clone", "--bare", origin, ".git")
	release("three", "ui@3.0.0")

	return root, repoDir, git(origin, "rev-parse", "v1.0.0")
}
