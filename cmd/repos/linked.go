package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// LinkedRepo is a git checkout outside REPOS_ROOT that `repos link`
// registered, as stored in linked.json.
type LinkedRepo struct {
	// Path is the checkout folder, written with ~ when under $HOME.
	Path string `json:"path"`
	// Identity is host/owner/repo, read from origin when linked.
	Identity string `json:"identity"`
}

// LocalRepo is a repo a query found: managed under REPOS_ROOT or linked.
type LocalRepo struct {
	// Rel is host/owner/repo.
	Rel string
	// Dir is the repo's folder: REPOS_ROOT/Rel, or the linked checkout.
	Dir    string
	Linked bool
}

// linkedConfigPath is where linked repos are kept, honoring XDG_CONFIG_HOME.
func linkedConfigPath() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "repos", "linked.json")
	}

	return filepath.Join(homeDir(), ".config", "repos", "linked.json")
}

// loadLinked reads the linked repos; none when the file doesn't exist.
func loadLinked() ([]LinkedRepo, error) {
	path := linkedConfigPath()

	data, err := os.ReadFile(path) //nolint:gosec // path is the user's own config file
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}

	var linked []LinkedRepo
	if err := json.Unmarshal(data, &linked); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}

	return linked, nil
}

// saveLinked writes the linked repos, replacing the file atomically.
func saveLinked(linked []LinkedRepo) error {
	path := linkedConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("creating %s: %w", filepath.Dir(path), err)
	}

	if linked == nil {
		linked = []LinkedRepo{}
	}

	data, err := json.MarshalIndent(linked, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding linked repos: %w", err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", tmp, err)
	}

	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replacing %s: %w", path, err)
	}

	return nil
}

// tildePath writes path with ~ when it is under $HOME.
func tildePath(path string) string {
	home := homeDir()
	if home == "" {
		return path
	}

	for _, h := range []string{home, realPath(home)} {
		if path == h {
			return "~"
		}

		if rest, ok := strings.CutPrefix(path, h+string(filepath.Separator)); ok {
			return "~/" + filepath.ToSlash(rest)
		}
	}

	return path
}

// realPath resolves symlinks in path, answering it cleaned when it can't.
func realPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}

	return filepath.Clean(path)
}

// isWithin reports whether path is dir or below it.
func isWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}

	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// samePath reports whether a and b name the same folder.
func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b) || realPath(a) == realPath(b)
}

// isCheckout reports whether dir is a git checkout (.git folder or file).
func isCheckout(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))

	return err == nil
}

// findRepos lists the repos under root and the linked ones, filtered by
// query like ListRepos. A linked repo whose folder is gone, or whose identity
// is also cloned under root, is skipped with a warning on warn.
func findRepos(root, query string, warn io.Writer) ([]LocalRepo, error) {
	managed, err := ListRepos(root, "")
	if err != nil {
		return nil, err
	}

	linked, err := loadLinked()
	if err != nil {
		return nil, err
	}

	repos := mergeLinked(root, managed, linked, warn)

	if query == "" {
		return repos, nil
	}

	byRel := make(map[string]LocalRepo, len(repos))
	rels := make([]string, 0, len(repos))

	for _, r := range repos {
		byRel[r.Rel] = r
		rels = append(rels, r.Rel)
	}

	matched := filterReposTiered(rels, strings.ToLower(query))
	found := make([]LocalRepo, 0, len(matched))

	for _, rel := range matched {
		found = append(found, byRel[rel])
	}

	return found, nil
}

// mergeLinked adds the usable linked repos to the managed ones, sorted.
func mergeLinked(root string, managed []string, linked []LinkedRepo, warn io.Writer) []LocalRepo {
	repos := make([]LocalRepo, 0, len(managed)+len(linked))
	seen := make(map[string]bool, len(managed)+len(linked))

	for _, rel := range managed {
		seen[rel] = true
		repos = append(repos, LocalRepo{Rel: rel, Dir: filepath.Join(root, rel)})
	}

	for _, l := range linked {
		rel := filepath.FromSlash(l.Identity)
		dir := expandTilde(l.Path)

		switch {
		case seen[rel]:
			_, _ = fmt.Fprintf(warn, "warning: linked %s (%s) is also cloned under %s; using that one (repos unlink %s)\n", l.Identity, l.Path, root, l.Path)
		case !isCheckout(dir):
			_, _ = fmt.Fprintf(warn, "warning: linked %s is gone: %s is not a git checkout (repos unlink %s)\n", l.Identity, l.Path, l.Path)
		default:
			seen[rel] = true
			repos = append(repos, LocalRepo{Rel: rel, Dir: dir, Linked: true})
		}
	}

	sort.Slice(repos, func(i, j int) bool { return repos[i].Rel < repos[j].Rel })

	return repos
}

// findLinked answers the usable linked repo with identity (host/owner/repo).
func findLinked(identity string) (LocalRepo, bool) {
	linked, err := loadLinked()
	if err != nil {
		return LocalRepo{}, false
	}

	for _, l := range linked {
		dir := expandTilde(l.Path)
		if l.Identity == identity && isCheckout(dir) {
			return LocalRepo{Rel: filepath.FromSlash(identity), Dir: dir, Linked: true}, true
		}
	}

	return LocalRepo{}, false
}

// linkedAt answers the linked repo whose checkout is dir.
func linkedAt(dir string) (LocalRepo, bool) {
	linked, err := loadLinked()
	if err != nil {
		return LocalRepo{}, false
	}

	for _, l := range linked {
		if samePath(expandTilde(l.Path), dir) {
			return LocalRepo{Rel: filepath.FromSlash(l.Identity), Dir: expandTilde(l.Path), Linked: true}, true
		}
	}

	return LocalRepo{}, false
}

// workDir is the folder to work in: the default branch's worktree of a
// managed repo, the checkout of a linked one.
func workDir(r LocalRepo) string {
	if r.Linked {
		return r.Dir
	}

	return defaultWorktreePath(r.Dir)
}

// gitDirOf is the folder git commands about r's refs and remotes run in:
// its .git folder, or a linked worktree checkout itself (.git is a file).
func gitDirOf(r LocalRepo) string {
	if r.Linked {
		if info, err := os.Stat(filepath.Join(r.Dir, ".git")); err != nil || !info.IsDir() {
			return r.Dir
		}
	}

	return filepath.Join(r.Dir, ".git")
}

// errLinked is the error for commands that won't touch a linked repo.
func errLinked(command string, r LocalRepo) error {
	return fmt.Errorf("%s is linked (%s): repos %s only changes repos under REPOS_ROOT", r.Rel, tildePath(r.Dir), command)
}
