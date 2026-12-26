package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// checkoutVersion answers the read-only folder of a repo at version (a tag,
// with or without its leading v, or a commit), adding it on first use. The
// folder is a detached worktree named @<tag>, so no branch's folder clashes.
func checkoutVersion(entry RepoEntry, version string) (dir, tag string, code int, err error) {
	if !entry.Bare {
		return "", "", ExitError, fmt.Errorf("%s is a single checkout, so --at can't add another folder to it", entry.Path)
	}

	bareDir := filepath.Join(entry.FullPath, ".git")

	tag, commit := findVersion(bareDir, version)
	if commit == "" {
		if err := gitCmdQuiet(bareDir, "fetch", "origin", "--tags"); err != nil {
			return "", "", ExitError, fmt.Errorf("fetching tags: %w", err)
		}

		tag, commit = findVersion(bareDir, version)
	}

	if commit == "" {
		return "", "", ExitNotFound, noVersion(bareDir, entry.Path, version)
	}

	dir = filepath.Join(entry.FullPath, "@"+tag)
	if _, err := os.Stat(dir); err == nil {
		return dir, tag, ExitOK, nil
	}

	_ = gitCmdQuiet(bareDir, "worktree", "prune")

	if err := gitCmdQuiet(bareDir, "worktree", "add", "--detach", dir, commit); err != nil {
		return "", "", ExitError, fmt.Errorf("adding %s: %w", dir, err)
	}

	return dir, tag, ExitOK, nil
}

// findVersion answers the tag or commit version names and the commit it is at,
// both empty when the clone has neither.
func findVersion(bareDir, version string) (name, commit string) {
	for _, tag := range []string{version, "v" + version} {
		if out, err := gitOutput(bareDir, "rev-parse", "--verify", "--quiet", "refs/tags/"+tag+"^{commit}"); err == nil {
			return tag, strings.TrimSpace(out)
		}
	}

	if commitPattern.MatchString(version) {
		if out, err := gitOutput(bareDir, "rev-parse", "--verify", "--quiet", version+"^{commit}"); err == nil {
			return version, strings.TrimSpace(out)
		}
	}

	return "", ""
}

// noVersion says that path has no such version, naming the tags that hold it
// (a monorepo's name@1.2.0).
func noVersion(bareDir, path, version string) error {
	const shown = 5

	var near []string

	if out, err := gitOutput(bareDir, "tag", "--list", "--sort=-creatordate"); err == nil {
		for tag := range strings.FieldsSeq(out) {
			if strings.Contains(tag, version) && len(near) < shown {
				near = append(near, tag)
			}
		}
	}

	if len(near) == 0 {
		return fmt.Errorf("%s has no tag or commit %q", path, version)
	}

	return fmt.Errorf("%s has no tag or commit %q; tags like it: %s", path, version, strings.Join(near, ", "))
}
