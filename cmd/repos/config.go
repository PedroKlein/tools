package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReposRoot returns the base directory for managed repos.
// Priority: REPOS_ROOT env var > default ~/Dev.
func ReposRoot() string {
	if root := os.Getenv("REPOS_ROOT"); root != "" {
		return expandTilde(root)
	}

	return filepath.Join(homeDir(), "Dev")
}

// homeDir returns the user's home directory.
func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		// Fallback
		return os.Getenv("HOME")
	}

	return home
}

// expandTilde expands a leading ~ to the home directory.
func expandTilde(path string) string {
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir(), path[2:])
	}

	if path == "~" {
		return homeDir()
	}

	return path
}

// isGitRepo checks if dir contains a git repository by looking for
// .git/ as a directory containing a config file. Returns false on any error
// or if .git is a file (worktree pointer).
func isGitRepo(dir string) bool {
	gitPath := filepath.Join(dir, ".git")

	info, err := os.Stat(gitPath)
	if err != nil || !info.IsDir() {
		return false
	}

	_, err = os.Stat(filepath.Join(gitPath, "config"))

	return err == nil
}

// isBareRepo checks if dir contains a bare git repository by looking for
// .git/config with core.bare = true. Returns false on any error or if
// the directory is not a bare repo. The .git entry must be a directory
// (not a file, which would be a worktree pointer).
func isBareRepo(dir string) bool {
	gitPath := filepath.Join(dir, ".git")

	info, err := os.Stat(gitPath)
	if err != nil || !info.IsDir() {
		return false
	}

	f, err := os.Open(filepath.Join(gitPath, "config")) //nolint:gosec // path is constructed from a validated repo directory
	if err != nil {
		return false
	}
	defer f.Close() //nolint:errcheck // read-only file, Close error is irrelevant

	inCore := false

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Section header
		if strings.HasPrefix(line, "[") {
			inCore = strings.EqualFold(line, "[core]")
			continue
		}

		if !inCore {
			continue
		}

		// Normalise: remove spaces around '='
		normalized := strings.ReplaceAll(line, " ", "")
		if normalized == "bare=true" {
			return true
		}
	}

	return false
}

// detectCurrentRepo determines which repo the CWD is inside: a managed one
// under REPOS_ROOT or a linked checkout. Returns an error when it is neither.
func detectCurrentRepo() (LocalRepo, error) {
	out, err := gitOutput(".", "rev-parse", "--git-common-dir")
	if err != nil {
		return LocalRepo{}, errors.New("not inside a git repository")
	}

	gitCommonDir := strings.TrimSpace(out)

	// Make absolute
	if !filepath.IsAbs(gitCommonDir) {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return LocalRepo{}, fmt.Errorf("getting working directory: %w", cwdErr)
		}

		gitCommonDir = filepath.Join(cwd, gitCommonDir)
	}

	gitCommonDir = filepath.Clean(gitCommonDir)

	// The repo root is the parent of .git/
	repoRoot := filepath.Dir(gitCommonDir)

	// Validate it's under REPOS_ROOT
	root := ReposRoot()

	rel, err := filepath.Rel(root, repoRoot)
	if err != nil || strings.HasPrefix(rel, "..") {
		if linked, ok := linkedAt(repoRoot); ok {
			return linked, nil
		}

		// A linked checkout can be a worktree of a repo elsewhere.
		if top, topErr := gitOutput(".", "rev-parse", "--show-toplevel"); topErr == nil {
			if linked, ok := linkedAt(strings.TrimSpace(top)); ok {
				return linked, nil
			}
		}

		return LocalRepo{}, fmt.Errorf("repo %s is not under REPOS_ROOT (%s) nor linked", repoRoot, root)
	}

	// Validate it's at the right depth (host/owner/repo = 3 parts)
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 3 {
		return LocalRepo{}, fmt.Errorf("repo path %s is not at expected depth (host/owner/repo)", rel)
	}

	return LocalRepo{Rel: rel, Dir: filepath.Join(root, rel)}, nil
}

// defaultWorktreePath returns the absolute path to the default branch worktree.
func defaultWorktreePath(repoPath string) string {
	bareDir := filepath.Join(repoPath, ".git")
	branch := detectDefaultBranch(bareDir)

	return filepath.Join(repoPath, branch)
}

// resolveRepo resolves a repo, managed or linked, either from an explicit
// query or from CWD.
func resolveRepo(query string) (LocalRepo, error) {
	if query == "" {
		return detectCurrentRepo()
	}

	repos, err := findRepos(ReposRoot(), query, os.Stderr)
	if err != nil {
		return LocalRepo{}, err
	}

	switch len(repos) {
	case 0:
		return LocalRepo{}, fmt.Errorf("no repo matching %q", query)
	case 1:
		return repos[0], nil
	default:
		return LocalRepo{}, fmt.Errorf("ambiguous query %q matches %d repos", query, len(repos))
	}
}
