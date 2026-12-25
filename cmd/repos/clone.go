package main

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CloneResult is the JSON output for a successful clone.
type CloneResult struct {
	Path     string `json:"path"`
	FullPath string `json:"fullPath"`
	Branch   string `json:"branch"`
	Remote   string `json:"remote"`
	Worktree string `json:"worktree"`
}

//nolint:gocognit,gocyclo // complex CLI handler with many flag combinations and output paths
func runClone(args []string) {
	if len(args) == 0 {
		if jsonOutput {
			writeJSONError("usage: repos clone <url> [-b branch] [--flat]", ExitError)
		}

		fmt.Fprintln(os.Stderr, "usage: repos clone <url> [-b branch] [--flat]")
		os.Exit(ExitError)
	}

	var url, branch string

	quiet := false
	flat := false

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-b", "--branch":
			if i+1 >= len(args) {
				if jsonOutput {
					writeJSONError("-b requires a branch name", ExitError)
				}

				fmt.Fprintln(os.Stderr, "error: -b requires a branch name")
				os.Exit(ExitError)
			}

			i++
			branch = args[i]
		case "-q", "--quiet":
			quiet = true
		case "--flat":
			flat = true
		default:
			if url == "" {
				url = args[i]
			} else {
				if jsonOutput {
					writeJSONError("unexpected argument: "+args[i], ExitError)
				}

				fmt.Fprintf(os.Stderr, "error: unexpected argument: %s\n", args[i])
				os.Exit(ExitError)
			}
		}
	}

	if url == "" {
		if jsonOutput {
			writeJSONError("usage: repos clone <url> [-b branch] [--flat]", ExitError)
		}

		fmt.Fprintln(os.Stderr, "usage: repos clone <url> [-b branch] [--flat]")
		os.Exit(ExitError)
	}

	host, owner, repo, err := ParseRemoteURL(url)
	if err != nil {
		failClone(fmt.Sprintf("error parsing URL: %v", err))
	}

	verbose := !quiet && !jsonOutput

	if flat {
		repoDir, prepErr := prepareRepoDir(host, owner, repo)
		if prepErr != nil {
			failClone(prepErr.Error())
		}

		if verbose {
			fmt.Printf("Cloning %s into %s...\n", url, repoDir)
		}

		runFlatClone(repoDir, url, branch, host, owner, repo, quiet)

		return
	}

	if verbose {
		fmt.Printf("Cloning %s into %s...\n", url, filepath.Join(ReposRoot(), host, owner, repo))
	}

	result, err := cloneBare(url, branch, verbose)
	if err != nil {
		failClone(err.Error())
	}

	if jsonOutput {
		writeJSON(result)
		return
	}

	if quiet {
		// Just print the worktree path for scripting
		fmt.Println(result.Worktree)
		return
	}

	fmt.Printf("\n%s/%s/%s\n  ├── .git/\n  └── %s/\n", host, owner, repo, result.Branch)

	// Run post-clone hooks
	runHooksForEvent("post-clone", []HookRepoInfo{{
		Path:   result.FullPath,
		Name:   repo,
		Host:   host,
		Owner:  owner,
		Branch: result.Branch,
	}})
}

// failClone reports a clone error in the current output mode and exits.
func failClone(msg string) {
	if jsonOutput {
		writeJSONError(msg, ExitError)
	}

	fmt.Fprintf(os.Stderr, "error: %s\n", msg)
	os.Exit(ExitError)
}

// prepareRepoDir creates the canonical directory for host/owner/repo, refusing
// one that already holds a repository.
func prepareRepoDir(host, owner, repo string) (string, error) {
	repoDir := filepath.Join(ReposRoot(), host, owner, repo)

	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err == nil {
		return "", fmt.Errorf("already exists: %s", repoDir)
	}

	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		return "", fmt.Errorf("creating directory: %w", err)
	}

	return repoDir, nil
}

// cloneBare clones url as a bare repository at its canonical path and adds the
// worktree for branch (the remote's default branch when empty). verbose streams
// git's own output. A failed clone leaves nothing behind.
func cloneBare(url, branch string, verbose bool) (CloneResult, error) {
	host, owner, repo, err := ParseRemoteURL(url)
	if err != nil {
		return CloneResult{}, err
	}

	repoDir, err := prepareRepoDir(host, owner, repo)
	if err != nil {
		return CloneResult{}, err
	}

	bareDir := filepath.Join(repoDir, ".git")

	var cloneErr error
	if verbose {
		cloneErr = gitCmd(repoDir, "clone", "--bare", url, ".git")
	} else {
		cloneErr = gitCmdQuiet(repoDir, "clone", "--bare", url, ".git")
	}

	if cloneErr != nil {
		if removeErr := os.RemoveAll(repoDir); removeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: cleanup failed: %v\n", removeErr)
		}

		return CloneResult{}, fmt.Errorf("cloning: %w", cloneErr)
	}

	// Configure fetch refspec, then fetch all remote branches.
	_ = gitCmdQuiet(bareDir, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	_ = gitCmdQuiet(bareDir, "fetch", "origin")

	worktreeBranch := cmp.Or(branch, detectDefaultBranch(bareDir))
	worktreeDir := filepath.Join(repoDir, worktreeBranch)

	if err := addDefaultWorktree(bareDir, worktreeDir, worktreeBranch); err != nil {
		return CloneResult{}, fmt.Errorf("bare repo cloned to %s but worktree add for %q failed, retry with: repos wt add %s: %w", bareDir, worktreeBranch, worktreeBranch, err)
	}

	// Set up tracking (best-effort; branch may already track after --track, and
	// an orphan branch has no remote yet).
	_ = gitCmdQuiet(bareDir, "branch", "--set-upstream-to=origin/"+worktreeBranch, worktreeBranch)

	return CloneResult{
		Path:     filepath.Join(host, owner, repo),
		FullPath: repoDir,
		Branch:   worktreeBranch,
		Remote:   url,
		Worktree: worktreeDir,
	}, nil
}

// runFlatClone performs a regular (non-bare) git clone into the canonical path.
func runFlatClone(repoDir, url, branch, host, owner, repo string, quiet bool) {
	cloneArgs := []string{"clone", url, "."}
	if branch != "" {
		cloneArgs = []string{"clone", "--branch", branch, url, "."}
	}

	var cloneErr error
	if quiet || jsonOutput {
		cloneErr = gitCmdQuiet(repoDir, cloneArgs...)
	} else {
		cloneErr = gitCmd(repoDir, cloneArgs...)
	}

	if cloneErr != nil {
		if removeErr := os.RemoveAll(repoDir); removeErr != nil {
			fmt.Fprintf(os.Stderr, "warning: cleanup failed: %v\n", removeErr)
		}

		if jsonOutput {
			writeJSONError(fmt.Sprintf("error cloning: %v", cloneErr), ExitError)
		}

		fmt.Fprintf(os.Stderr, "error cloning: %v\n", cloneErr)
		os.Exit(ExitError)
	}

	// Detect the checked-out branch
	checkedOut := branch
	if checkedOut == "" {
		if out, err := gitOutput(repoDir, "symbolic-ref", "--short", "HEAD"); err == nil {
			checkedOut = strings.TrimSpace(out)
		} else {
			checkedOut = "main"
		}
	}

	relPath := filepath.Join(host, owner, repo)

	if jsonOutput {
		writeJSON(CloneResult{
			Path:     relPath,
			FullPath: repoDir,
			Branch:   checkedOut,
			Remote:   url,
			Worktree: repoDir,
		})

		return
	}

	if quiet {
		fmt.Println(repoDir)
		return
	}

	fmt.Printf("\n%s/%s/%s (flat)\n", host, owner, repo)

	// Run post-clone hooks
	runHooksForEvent("post-clone", []HookRepoInfo{{
		Path:   repoDir,
		Name:   repo,
		Host:   host,
		Owner:  owner,
		Branch: checkedOut,
	}})
}

// addDefaultWorktree creates the initial worktree for a freshly-cloned bare
// repository, trying three strategies in cascade:
//
//  1. Plain `worktree add <dir> <branch>` — works when the local branch
//     already exists (the normal case after a bare clone with commits).
//  2. `worktree add --track -b <branch> <dir> origin/<branch>` — creates a
//     new local tracking branch when only the remote ref exists.
//  3. `worktree add --orphan -b <branch> <dir>` — for empty repositories
//     that have no commits on any branch; produces a worktree ready to
//     receive the first commit. Requires git 2.42+.
//
// Returns a wrapped error carrying every attempt's captured stderr when all
// three fail.
func addDefaultWorktree(bareDir, worktreeDir, branch string) error {
	err := gitCmdQuiet(bareDir, "worktree", "add", worktreeDir, branch)
	if err == nil {
		return nil
	}

	trackErr := gitCmdQuiet(bareDir, "worktree", "add", "--track", "-b", branch, worktreeDir, "origin/"+branch)
	if trackErr == nil {
		return nil
	}

	orphanErr := gitCmdQuiet(bareDir, "worktree", "add", "--orphan", "-b", branch, worktreeDir)
	if orphanErr == nil {
		return nil
	}

	return fmt.Errorf("%w (track: %w; orphan: %w)", err, trackErr, orphanErr)
}

// fallbackDefaultBranch is the branch name assumed when origin/HEAD cannot be
// determined and neither 'main' nor 'master' exists on the remote.
const fallbackDefaultBranch = "main"

// detectDefaultBranch determines the default branch name for a bare repo.
// It uses origin/HEAD as the source of truth — this reflects the remote's
// declared default and is not polluted by local worktree creation (unlike HEAD).
func detectDefaultBranch(bareDir string) string {
	// Prefer origin/HEAD: set by the remote and unaffected by worktree ops.
	out, err := gitOutput(bareDir, "symbolic-ref", "refs/remotes/origin/HEAD")
	if err == nil {
		ref := strings.TrimSpace(out)
		if after, ok := strings.CutPrefix(ref, "refs/remotes/origin/"); ok {
			return after
		}
	}

	// Fallback: check if main or master exists on the remote.
	for _, candidate := range []string{fallbackDefaultBranch, "master"} {
		if err := gitCmdQuiet(bareDir, "rev-parse", "--verify", "refs/remotes/origin/"+candidate); err == nil {
			return candidate
		}
	}

	return fallbackDefaultBranch
}

// gitCmd runs a git command in the given directory, inheriting stdout/stderr.
func gitCmd(dir string, args ...string) error {
	cmd := gitCommand(dir, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %v: %w", args, err)
	}

	return nil
}

// gitOutput runs a git command and returns stdout.
func gitOutput(dir string, args ...string) (string, error) {
	cmd := gitCommand(dir, args...)
	out, err := cmd.Output()

	return string(out), err
}

// gitCommand creates an exec.Cmd for git in the given directory.
func gitCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir

	return cmd
}
