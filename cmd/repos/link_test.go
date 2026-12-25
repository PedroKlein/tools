package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// linkEnv points HOME, XDG_CONFIG_HOME and REPOS_ROOT at fresh folders and
// answers home and root (symlinks resolved, as git reports them).
func linkEnv(t *testing.T) (home, root string) {
	t.Helper()

	home = realPath(t.TempDir())
	root = filepath.Join(home, "Dev")

	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("REPOS_ROOT", root)

	return home, root
}

// makeCheckout makes a git checkout at dir with origin (none when empty).
func makeCheckout(t *testing.T, dir, origin string) {
	t.Helper()

	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := gitCmdQuiet(dir, "init", "--quiet", "-b", "main"); err != nil {
		t.Fatalf("git init: %v", err)
	}

	if origin == "" {
		return
	}

	if err := gitCmdQuiet(dir, "remote", "add", "origin", origin); err != nil {
		t.Fatalf("git remote add: %v", err)
	}
}

// makeManaged makes a bare-layout repo at root/rel.
func makeManaged(t *testing.T, root, rel string) {
	t.Helper()

	gitDir := filepath.Join(root, rel, ".git")
	if err := os.MkdirAll(gitDir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(gitDir, "config"), []byte("[core]\n\tbare = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTildePath(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "home itself", path: home, want: "~"},
		{name: "under home", path: filepath.Join(home, "dotfiles"), want: "~/dotfiles"},
		{name: "nested under home", path: filepath.Join(home, "a", "b"), want: "~/a/b"},
		{name: "sibling with home as prefix", path: home + "x", want: home + "x"},
		{name: "outside home", path: "/opt/src", want: "/opt/src"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tildePath(tt.path); got != tt.want {
				t.Errorf("tildePath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestIsWithin(t *testing.T) {
	tests := []struct {
		name      string
		path, dir string
		want      bool
	}{
		{name: "same", path: "/a/Dev", dir: "/a/Dev", want: true},
		{name: "below", path: "/a/Dev/github.com/x/y", dir: "/a/Dev", want: true},
		{name: "sibling with prefix", path: "/a/Dev2", dir: "/a/Dev", want: false},
		{name: "outside", path: "/a/dotfiles", dir: "/a/Dev", want: false},
		{name: "parent", path: "/a", dir: "/a/Dev", want: false},
		{name: "dotdot-named child", path: "/a/Dev/..x", dir: "/a/Dev", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isWithin(tt.path, tt.dir); got != tt.want {
				t.Errorf("isWithin(%q, %q) = %v, want %v", tt.path, tt.dir, got, tt.want)
			}
		})
	}
}

func TestAddLinked(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)

	existing := []LinkedRepo{{Path: "~/dotfiles", Identity: "github.com/me/dotfiles"}}

	tests := []struct {
		name      string
		candidate LinkedRepo
		wantAdded bool
		wantLen   int
		wantErr   string
	}{
		{
			name:      "new path and identity",
			candidate: LinkedRepo{Path: "~/notes", Identity: "github.com/me/notes"},
			wantAdded: true,
			wantLen:   2,
		},
		{
			name:      "same path is a no-op",
			candidate: LinkedRepo{Path: "~/dotfiles", Identity: "github.com/me/dotfiles"},
			wantLen:   1,
		},
		{
			name:      "same path written absolute is a no-op",
			candidate: LinkedRepo{Path: filepath.Join(home, "dotfiles"), Identity: "github.com/me/dotfiles"},
			wantLen:   1,
		},
		{
			name:      "same identity elsewhere is refused",
			candidate: LinkedRepo{Path: "~/other-dotfiles", Identity: "github.com/me/dotfiles"},
			wantLen:   1,
			wantErr:   "already linked at ~/dotfiles",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, added, err := addLinked(existing, tt.candidate)

			switch {
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			}

			if added != tt.wantAdded || len(got) != tt.wantLen {
				t.Errorf("added = %v, len = %d; want %v, %d", added, len(got), tt.wantAdded, tt.wantLen)
			}

			if len(existing) != 1 {
				t.Errorf("addLinked changed its input: %v", existing)
			}
		})
	}
}

func TestMatchLinked(t *testing.T) {
	home := realPath(t.TempDir())
	t.Setenv("HOME", home)

	linked := []LinkedRepo{
		{Path: "~/dotfiles", Identity: "github.com/me/dotfiles"},
		{Path: "~/work/dotfiles", Identity: "github.example.com/team/dotfiles"},
		{Path: "~/notes", Identity: "github.com/me/notes"},
	}

	tests := []struct {
		name  string
		query string
		want  []int
	}{
		{name: "by tilde path", query: "~/work/dotfiles", want: []int{1}},
		{name: "by absolute path", query: filepath.Join(home, "notes"), want: []int{2}},
		{name: "by unique name", query: "notes", want: []int{2}},
		{name: "by identity", query: "github.com/me/dotfiles", want: []int{0}},
		{name: "ambiguous name", query: "dotfiles", want: []int{0, 1}},
		{name: "case-insensitive owner", query: "TEAM", want: []int{1}},
		{name: "no match", query: "nope", want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchLinked(linked, tt.query); !slices.Equal(got, tt.want) {
				t.Errorf("matchLinked(%q) = %v, want %v", tt.query, got, tt.want)
			}
		})
	}
}

func TestMergeLinked(t *testing.T) {
	home, root := linkEnv(t)

	makeCheckout(t, filepath.Join(home, "dotfiles"), "")
	makeManaged(t, root, filepath.Join("github.com", "me", "tools"))

	managed := []string{filepath.Join("github.com", "me", "tools")}
	linked := []LinkedRepo{
		{Path: "~/dotfiles", Identity: "github.com/me/dotfiles"},
		{Path: "~/gone", Identity: "github.com/me/gone"},
		{Path: "~/dotfiles", Identity: "github.com/me/tools"},
	}

	var warn strings.Builder

	got := mergeLinked(root, managed, linked, &warn)

	want := []LocalRepo{
		{Rel: filepath.Join("github.com", "me", "dotfiles"), Dir: filepath.Join(home, "dotfiles"), Linked: true},
		{Rel: filepath.Join("github.com", "me", "tools"), Dir: filepath.Join(root, "github.com", "me", "tools")},
	}

	if !slices.Equal(got, want) {
		t.Errorf("mergeLinked = %+v, want %+v", got, want)
	}

	for _, w := range []string{"github.com/me/gone is gone", "github.com/me/tools (~/dotfiles) is also cloned"} {
		if !strings.Contains(warn.String(), w) {
			t.Errorf("warnings %q lack %q", warn.String(), w)
		}
	}
}

func TestLink(t *testing.T) {
	home, root := linkEnv(t)

	dotfiles := filepath.Join(home, "dotfiles")
	makeCheckout(t, dotfiles, "git@github.com:me/dotfiles.git")
	makeCheckout(t, filepath.Join(home, "no-origin"), "")
	makeCheckout(t, filepath.Join(home, "tools-copy"), "https://github.com/me/tools.git")
	makeCheckout(t, filepath.Join(root, "scratch", "inside"), "git@github.com:me/inside.git")
	makeManaged(t, root, filepath.Join("github.com", "me", "tools"))

	if err := os.MkdirAll(filepath.Join(dotfiles, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(home, "plain"), 0o750); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		path      string
		wantAdded bool
		wantErr   string
	}{
		{name: "missing folder", path: "~/missing", wantErr: "is not a directory"},
		{name: "not a git checkout", path: "~/plain", wantErr: "is not a git checkout"},
		{name: "no origin", path: "~/no-origin", wantErr: "has no origin remote"},
		{name: "inside REPOS_ROOT", path: filepath.Join(root, "scratch", "inside"), wantErr: "is inside REPOS_ROOT"},
		{name: "identity managed under root", path: "~/tools-copy", wantErr: "github.com/me/tools is already managed"},
		{name: "links a checkout", path: "~/dotfiles", wantAdded: true},
		{name: "linking again is a no-op", path: dotfiles},
		{name: "a subfolder names its checkout", path: filepath.Join(dotfiles, "sub")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry, added, err := link(root, tt.path)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatalf("link(%q): %v", tt.path, err)
			}

			if added != tt.wantAdded {
				t.Errorf("added = %v, want %v", added, tt.wantAdded)
			}

			want := RepoEntry{
				Path: filepath.Join("github.com", "me", "dotfiles"), FullPath: dotfiles,
				Host: "github.com", Owner: "me", Repo: "dotfiles",
				DefaultBranch: fallbackDefaultBranch, Worktree: dotfiles, Linked: true,
			}
			if entry != want {
				t.Errorf("entry = %+v, want %+v", entry, want)
			}
		})
	}

	stored, err := loadLinked()
	if err != nil {
		t.Fatal(err)
	}

	if want := []LinkedRepo{{Path: "~/dotfiles", Identity: "github.com/me/dotfiles"}}; !slices.Equal(stored, want) {
		t.Errorf("linked.json = %+v, want %+v", stored, want)
	}
}

//nolint:gocyclo // one shared linked fixture checked command by command
func TestLinkedReposAcrossCommands(t *testing.T) {
	home, root := linkEnv(t)

	dotfiles := filepath.Join(home, "dotfiles")
	makeCheckout(t, dotfiles, "git@github.com:me/dotfiles.git")
	makeManaged(t, root, filepath.Join("github.com", "me", "tools"))

	if _, _, err := link(root, dotfiles); err != nil {
		t.Fatal(err)
	}

	rel := filepath.Join("github.com", "me", "dotfiles")

	t.Run("find lists it with the managed ones", func(t *testing.T) {
		found, err := findRepos(root, "", &strings.Builder{})
		if err != nil {
			t.Fatal(err)
		}

		if got := rels(found); !slices.Equal(got, []string{rel, filepath.Join("github.com", "me", "tools")}) {
			t.Errorf("findRepos = %v", got)
		}
	})

	t.Run("resolve answers its identity without cloning", func(t *testing.T) {
		result, code, err := resolve(parseResolveTarget("github.com/me/dotfiles"), false)
		if err != nil || code != ExitOK {
			t.Fatalf("resolve: %v (exit %d)", err, code)
		}

		if !result.Linked || result.Cloned || result.Worktree != dotfiles || result.Identity != "github.com/me/dotfiles" {
			t.Errorf("result = %+v", result)
		}
	})

	t.Run("resolve answers a query", func(t *testing.T) {
		result, _, err := resolve(parseResolveTarget("dotfiles"), false)
		if err != nil || result.FullPath != dotfiles {
			t.Errorf("resolve(dotfiles) = %+v, %v", result, err)
		}
	})

	t.Run("wt and rm see it as linked, tidy refuses it", func(t *testing.T) {
		checkLinkedRefusals(t, root)
	})

	t.Run("unlink forgets it and leaves the folder", func(t *testing.T) {
		removed, err := unlink("dotfiles")
		if err != nil || removed.Identity != "github.com/me/dotfiles" {
			t.Fatalf("unlink = %+v, %v", removed, err)
		}

		if !isCheckout(dotfiles) {
			t.Error("unlink touched the checkout")
		}

		var le *linkError
		if _, err := unlink("dotfiles"); !errors.As(err, &le) || le.code != ExitNotFound {
			t.Errorf("second unlink err = %v, want not found", err)
		}
	})
}

// checkLinkedRefusals checks that the linked dotfiles resolve as linked (wt
// and rm refuse those) and that tidy refuses or skips it.
func checkLinkedRefusals(t *testing.T, root string) {
	t.Helper()

	repo, err := resolveRepo("dotfiles")
	if err != nil || !repo.Linked {
		t.Fatalf("resolveRepo = %+v, %v", repo, err)
	}

	if _, tidyErr := tidyTargets(root, "dotfiles", &strings.Builder{}); tidyErr == nil || !strings.Contains(tidyErr.Error(), "is linked") {
		t.Errorf("tidyTargets(dotfiles) err = %v", tidyErr)
	}

	var warn strings.Builder

	targets, err := tidyTargets(root, "me", &warn)
	if err != nil || !slices.Equal(targets, []string{filepath.Join("github.com", "me", "tools")}) {
		t.Errorf("tidyTargets(me) = %v, %v", targets, err)
	}

	if !strings.Contains(warn.String(), "skipping linked") {
		t.Errorf("tidy warnings = %q", warn.String())
	}
}
