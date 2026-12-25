package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// linkError is a link/unlink failure with the exit code that goes with it.
type linkError struct {
	msg  string
	code int
}

func (e *linkError) Error() string { return e.msg }

// runLink registers a git checkout outside REPOS_ROOT.
func runLink(args []string) {
	if len(args) != 1 {
		failWith("usage: repos link <path>", ExitError)
	}

	entry, added, err := link(ReposRoot(), args[0])
	if err != nil {
		failWith(err.Error(), ExitError)
	}

	if jsonOutput {
		writeJSON(entry)
		return
	}

	verb := "linked"
	if !added {
		verb = "already linked"
	}

	fmt.Printf("%s %s → %s\n", verb, entry.Path, tildePath(entry.FullPath))
}

// link registers the checkout at path, answering its entry and whether it
// was new (linking a linked path again changes nothing).
func link(root, path string) (RepoEntry, bool, error) {
	candidate, err := inspectCheckout(path)
	if err != nil {
		return RepoEntry{}, false, err
	}

	if linkErr := checkLinkable(root, candidate); linkErr != nil {
		return RepoEntry{}, false, linkErr
	}

	linked, err := loadLinked()
	if err != nil {
		return RepoEntry{}, false, err
	}

	updated, added, err := addLinked(linked, candidate)
	if err != nil {
		return RepoEntry{}, false, err
	}

	if added {
		if err := saveLinked(updated); err != nil {
			return RepoEntry{}, false, err
		}
	}

	dir := expandTilde(candidate.Path)

	return repoEntryOf(LocalRepo{Rel: filepath.FromSlash(candidate.Identity), Dir: dir, Linked: true}), added, nil
}

// inspectCheckout reads the checkout at path: its top folder and, from its
// origin remote, its identity.
func inspectCheckout(path string) (LinkedRepo, error) {
	abs, err := filepath.Abs(expandTilde(path))
	if err != nil {
		return LinkedRepo{}, fmt.Errorf("resolving %s: %w", path, err)
	}

	if info, statErr := os.Stat(abs); statErr != nil || !info.IsDir() {
		return LinkedRepo{}, fmt.Errorf("%s is not a directory", abs)
	}

	top, err := gitOutput(abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return LinkedRepo{}, fmt.Errorf("%s is not a git checkout", abs)
	}

	dir := filepath.Clean(strings.TrimSpace(top))

	origin, err := gitOutput(dir, "remote", "get-url", "origin")
	if err != nil || strings.TrimSpace(origin) == "" {
		return LinkedRepo{}, fmt.Errorf("%s has no origin remote to name it by", dir)
	}

	host, owner, repo, err := ParseRemoteURL(strings.TrimSpace(origin))
	if err != nil {
		return LinkedRepo{}, fmt.Errorf("reading origin of %s: %w", dir, err)
	}

	return LinkedRepo{Path: tildePath(dir), Identity: host + "/" + owner + "/" + repo}, nil
}

// checkLinkable refuses a checkout inside root or one whose identity root
// already holds.
func checkLinkable(root string, candidate LinkedRepo) error {
	dir := expandTilde(candidate.Path)

	if isWithin(realPath(dir), realPath(root)) {
		return fmt.Errorf("%s is inside REPOS_ROOT (%s); link only checkouts outside it (repos migrate moves one into the layout)", dir, root)
	}

	if managed := filepath.Join(root, filepath.FromSlash(candidate.Identity)); isGitRepo(managed) {
		return fmt.Errorf("%s is already managed at %s; use that one (or repos rm it first)", candidate.Identity, managed)
	}

	return nil
}

// addLinked adds candidate to linked. The same path again changes nothing;
// another path with the same identity is refused.
func addLinked(linked []LinkedRepo, candidate LinkedRepo) ([]LinkedRepo, bool, error) {
	dir := expandTilde(candidate.Path)

	for _, l := range linked {
		if samePath(expandTilde(l.Path), dir) {
			return linked, false, nil
		}

		if l.Identity == candidate.Identity {
			return linked, false, fmt.Errorf("%s is already linked at %s (repos unlink %s first)", l.Identity, l.Path, l.Path)
		}
	}

	return append(slices.Clone(linked), candidate), true, nil
}

// runUnlink forgets a linked repo, leaving its folder alone.
func runUnlink(args []string) {
	if len(args) != 1 {
		failWith("usage: repos unlink <query|path>", ExitError)
	}

	removed, err := unlink(args[0])
	if err != nil {
		code := ExitError

		var le *linkError
		if errors.As(err, &le) {
			code = le.code
		}

		failWith(err.Error(), code)
	}

	if jsonOutput {
		writeJSON(struct {
			Unlinked string `json:"unlinked"`
			Path     string `json:"path"`
		}{Unlinked: removed.Identity, Path: expandTilde(removed.Path)})

		return
	}

	fmt.Printf("unlinked %s (%s left untouched)\n", removed.Identity, removed.Path)
}

// unlink removes the linked entry query names.
func unlink(query string) (LinkedRepo, error) {
	linked, err := loadLinked()
	if err != nil {
		return LinkedRepo{}, err
	}

	matches := matchLinked(linked, query)

	switch len(matches) {
	case 0:
		return LinkedRepo{}, &linkError{msg: fmt.Sprintf("no linked repo matching %q", query), code: ExitNotFound}
	case 1:
	default:
		names := make([]string, 0, len(matches))
		for _, i := range matches {
			names = append(names, linked[i].Identity)
		}

		return LinkedRepo{}, &linkError{
			msg:  fmt.Sprintf("ambiguous query %q matches %d linked repos: %s", query, len(matches), strings.Join(names, ", ")),
			code: ExitAmbiguous,
		}
	}

	removed := linked[matches[0]]
	if err := saveLinked(slices.Delete(slices.Clone(linked), matches[0], matches[0]+1)); err != nil {
		return LinkedRepo{}, err
	}

	return removed, nil
}

// matchLinked answers the indexes of the entries query names: by path when
// it names a linked folder, else by identity like ListRepos's query.
func matchLinked(linked []LinkedRepo, query string) []int {
	if abs, err := filepath.Abs(expandTilde(query)); err == nil {
		for i, l := range linked {
			if samePath(expandTilde(l.Path), abs) {
				return []int{i}
			}
		}
	}

	rels := make([]string, 0, len(linked))
	for _, l := range linked {
		rels = append(rels, filepath.FromSlash(l.Identity))
	}

	var matches []int

	for _, rel := range filterReposTiered(rels, strings.ToLower(query)) {
		matches = append(matches, slices.Index(rels, rel))
	}

	return matches
}
