package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseSearchArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    searchOptions
		wantErr bool
	}{
		{name: "defaults", args: nil, want: searchOptions{limit: defaultSearchLimit}},
		{name: "query and remote", args: []string{"pi", "--remote"}, want: searchOptions{query: "pi", remote: true, limit: defaultSearchLimit}},
		{name: "limit", args: []string{"-r", "-n", "25", "x"}, want: searchOptions{query: "x", remote: true, limit: 25}},
		{name: "limit out of range", args: []string{"-n", "0"}, wantErr: true},
		{name: "limit missing", args: []string{"--limit"}, wantErr: true},
		{name: "two queries", args: []string{"a", "b"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSearchArgs(tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}

			if !tt.wantErr && got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestMergeSearch(t *testing.T) {
	locals := []RepoEntry{{Host: "github.com", Owner: "me", Repo: "a", FullPath: "/dev/github.com/me/a", Worktree: "/dev/github.com/me/a/main"}}
	remotes := []RemoteRepo{
		{Identity: "github.com/me/a", Host: "github.com", Owner: "me", Repo: "a", Description: "local one", Private: true, Account: "github.com/me"},
		{Identity: "github.com/org/b", Host: "github.com", Owner: "org", Repo: "b", Description: "remote one", Account: "github.com/me"},
	}

	got := mergeSearch(locals, remotes)
	want := []SearchEntry{
		{
			Identity: "github.com/me/a", Host: "github.com", Owner: "me", Repo: "a", Description: "local one", Local: true,
			FullPath: "/dev/github.com/me/a", Worktree: "/dev/github.com/me/a/main", Private: true, Account: "github.com/me",
		},
		{Identity: "github.com/org/b", Host: "github.com", Owner: "org", Repo: "b", Description: "remote one", Account: "github.com/me"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeSearch:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseResolveTarget(t *testing.T) {
	tests := []struct {
		arg  string
		want resolveTarget
	}{
		{arg: "git@github.com:me/a.git", want: resolveTarget{host: "github.com", owner: "me", repo: "a", url: "git@github.com:me/a.git"}},
		{arg: "https://ghe.example.com/org/b", want: resolveTarget{host: "ghe.example.com", owner: "org", repo: "b", url: "https://ghe.example.com/org/b"}},
		{arg: "github.com/me/a", want: resolveTarget{host: "github.com", owner: "me", repo: "a"}},
		{arg: "github.com/me/a.git/", want: resolveTarget{host: "github.com", owner: "me", repo: "a"}},
		{arg: "me/a", want: resolveTarget{query: "me/a"}},
		{arg: "duto", want: resolveTarget{query: "duto"}},
	}

	for _, tt := range tests {
		if got := parseResolveTarget(tt.arg); got != tt.want {
			t.Errorf("parseResolveTarget(%q) = %+v, want %+v", tt.arg, got, tt.want)
		}
	}
}

// makeBareRepo lays out a bare repo with origin/HEAD and its default worktree.
func makeBareRepo(t *testing.T, root, rel, branch string, withWorktree bool) {
	t.Helper()

	gitDir := filepath.Join(root, rel, ".git")
	if err := os.MkdirAll(filepath.Join(gitDir, "refs", "remotes", "origin"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[core]\n\tbare = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	head := "ref: refs/remotes/origin/" + branch + "\n"
	if err := os.WriteFile(filepath.Join(gitDir, "refs", "remotes", "origin", "HEAD"), []byte(head), 0o600); err != nil {
		t.Fatal(err)
	}

	if withWorktree {
		if err := os.MkdirAll(filepath.Join(root, rel, branch), 0o750); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNewRepoEntryWorktree(t *testing.T) {
	root := t.TempDir()
	makeBareRepo(t, root, "github.com/me/a", "trunk", true)
	makeBareRepo(t, root, "github.com/me/b", "main", false)

	a := NewRepoEntry(root, filepath.Join("github.com", "me", "a"))
	if a.DefaultBranch != "trunk" || a.Worktree != filepath.Join(root, "github.com", "me", "a", "trunk") {
		t.Fatalf("bare repo with worktree: %+v", a)
	}

	b := NewRepoEntry(root, filepath.Join("github.com", "me", "b"))
	if b.DefaultBranch != "main" || b.Worktree != "" {
		t.Fatalf("bare repo without its worktree: %+v", b)
	}
}

func TestResolveLocal(t *testing.T) {
	root := t.TempDir()
	t.Setenv("REPOS_ROOT", root)
	makeBareRepo(t, root, "github.com/me/alpha", "main", true)
	makeBareRepo(t, root, "github.com/me/alps", "main", true)

	tests := []struct {
		name     string
		target   resolveTarget
		wantCode int
		wantID   string
	}{
		{name: "identity", target: resolveTarget{host: "github.com", owner: "me", repo: "alpha"}, wantCode: ExitOK, wantID: "github.com/me/alpha"},
		{name: "url", target: parseResolveTarget("git@github.com:me/alps.git"), wantCode: ExitOK, wantID: "github.com/me/alps"},
		{name: "query", target: resolveTarget{query: "alpha"}, wantCode: ExitOK, wantID: "github.com/me/alpha"},
		{name: "ambiguous query", target: resolveTarget{query: "al"}, wantCode: ExitAmbiguous},
		{name: "unknown query", target: resolveTarget{query: "zzz"}, wantCode: ExitNotFound},
		{name: "not cloned", target: resolveTarget{host: "github.com", owner: "me", repo: "gone", url: "git@github.com:me/gone.git"}, wantCode: ExitNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, code, err := resolve(tt.target, false)
			if code != tt.wantCode {
				t.Fatalf("code = %d (err %v), want %d", code, err, tt.wantCode)
			}

			if tt.wantCode != ExitOK {
				return
			}

			if err != nil || got.Identity != tt.wantID || !got.Local || got.Cloned || got.Worktree == "" {
				t.Fatalf("resolve = %+v, %v; want local %s with its worktree", got, err, tt.wantID)
			}
		})
	}
}
