package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RepoInfo holds detailed information about a single repository.
type RepoInfo struct {
	Path          string   `json:"path"`
	FullPath      string   `json:"fullPath"`
	Remote        string   `json:"remote"`
	DefaultBranch string   `json:"defaultBranch"`
	Worktrees     []string `json:"worktrees"`
	Dirty         bool     `json:"dirty"`
	Bare          bool     `json:"bare"`
	// Linked is set for a checkout outside REPOS_ROOT that `repos link` added.
	Linked bool `json:"linked,omitempty"`
}

func runInfo(args []string) {
	if len(args) == 0 {
		if jsonOutput {
			writeJSONError("usage: repos info <query>", ExitError)
		}

		fmt.Fprintln(os.Stderr, "usage: repos info <query>")
		os.Exit(ExitError)
	}

	query := args[0]
	root := ReposRoot()

	repos, err := findRepos(root, query, os.Stderr)
	if err != nil {
		if jsonOutput {
			writeJSONError(err.Error(), ExitError)
		}

		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(ExitError)
	}

	switch len(repos) {
	case 0:
		if jsonOutput {
			writeJSONError(fmt.Sprintf("no repo matching %q", query), ExitNotFound)
		}

		fmt.Fprintf(os.Stderr, "no repo matching %q\n", query)
		os.Exit(ExitNotFound)
	case 1:
		// single match, proceed below
	default:
		if jsonOutput {
			writeJSONError(fmt.Sprintf("ambiguous query %q matches %d repos", query, len(repos)), ExitAmbiguous)
		}

		fmt.Fprintf(os.Stderr, "ambiguous query %q matches %d repos:\n", query, len(repos))

		for _, r := range repos {
			fmt.Fprintf(os.Stderr, "  %s\n", r.Rel)
		}

		os.Exit(ExitAmbiguous)
	}

	info := getRepoInfo(repos[0])

	if jsonOutput {
		writeJSON(info)
		return
	}

	// Human-readable output
	fmt.Println(info.Path)

	if info.Linked {
		fmt.Printf("  linked:    %s\n", tildePath(info.FullPath))
	}

	fmt.Printf("  remote:    %s\n", info.Remote)
	fmt.Printf("  branch:    %s\n", info.DefaultBranch)
	fmt.Printf("  worktrees: %s\n", strings.Join(info.Worktrees, ", "))

	if info.Dirty {
		fmt.Printf("  status:    dirty\n")
	} else {
		fmt.Printf("  status:    clean\n")
	}
}

// getRepoInfo gathers information about a single repository.
func getRepoInfo(r LocalRepo) RepoInfo {
	repoPath := r.Dir
	gitDir := gitDirOf(r)
	bare := !r.Linked && isBareRepo(repoPath)

	info := RepoInfo{
		Path:     r.Rel,
		FullPath: repoPath,
		Bare:     bare,
		Linked:   r.Linked,
	}

	// Remote URL
	if url, err := gitOutput(gitDir, "remote", "get-url", "origin"); err == nil {
		info.Remote = strings.TrimSpace(url)
	}

	if bare {
		getBareRepoInfo(&info, repoPath, gitDir)
	} else {
		getFlatRepoInfo(&info, repoPath)
	}

	if r.Linked {
		// Like list: the remote's default branch, not the checked-out one.
		info.DefaultBranch = defaultBranchOf(gitDir)
		info.Worktrees = []string{repoPath}
	}

	return info
}

func getBareRepoInfo(info *RepoInfo, repoPath, gitDir string) {
	info.DefaultBranch = detectDefaultBranch(gitDir)

	out, err := gitOutput(gitDir, "worktree", "list", "--porcelain")
	if err == nil {
		for line := range strings.SplitSeq(out, "\n") {
			if !strings.HasPrefix(line, "worktree ") {
				continue
			}

			wtPath := strings.TrimPrefix(line, "worktree ")
			if wtPath == gitDir {
				continue
			}

			info.Worktrees = append(info.Worktrees, filepath.Base(wtPath))
		}
	}

	for _, wt := range info.Worktrees {
		wtPath := filepath.Join(repoPath, wt)

		statusOut, err := gitOutput(wtPath, "status", "--porcelain")
		if err != nil {
			continue
		}

		if strings.TrimSpace(statusOut) != "" {
			info.Dirty = true
			break
		}
	}
}

func getFlatRepoInfo(info *RepoInfo, repoPath string) {
	if branchOut, err := gitOutput(repoPath, "symbolic-ref", "--short", "HEAD"); err == nil {
		info.DefaultBranch = strings.TrimSpace(branchOut)
	}

	statusOut, err := gitOutput(repoPath, "status", "--porcelain")
	if err == nil && strings.TrimSpace(statusOut) != "" {
		info.Dirty = true
	}
}
