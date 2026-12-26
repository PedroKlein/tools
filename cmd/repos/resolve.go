package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ResolveResult is a repo `repos resolve` found: its RepoEntry plus its
// identity, whether it is local, and whether this call cloned it.
type ResolveResult struct {
	RepoEntry

	Identity string `json:"identity"`
	Local    bool   `json:"local"`
	Cloned   bool   `json:"cloned"`
	CloneURL string `json:"cloneUrl,omitempty"`
	// Version is the tag or commit that Worktree is at, with --at.
	Version string `json:"version,omitempty"`
}

// resolveTarget is what a resolve argument names.
type resolveTarget struct {
	host, owner, repo string
	// url is set when the argument was a clone URL.
	url string
	// query is set when the argument is a local search instead.
	query string
}

// parseResolveTarget reads a clone URL, an identity (host/owner/repo, the
// host holding a dot) or, failing both, a local query.
func parseResolveTarget(arg string) resolveTarget {
	arg = strings.TrimSpace(arg)

	if host, owner, repo, err := ParseRemoteURL(strings.TrimSuffix(arg, "/")); err == nil {
		return resolveTarget{host: host, owner: owner, repo: repo, url: arg}
	}

	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(arg, "/"), ".git"), "/")
	if len(parts) == 3 && strings.Contains(parts[0], ".") && parts[1] != "" && parts[2] != "" {
		return resolveTarget{host: parts[0], owner: parts[1], repo: parts[2]}
	}

	return resolveTarget{query: arg}
}

// runResolve answers where a repo lives locally, cloning it with --clone, or
// where its code at a version is with --at.
func runResolve(args []string) {
	var arg, version string

	clone := false

	for i := 0; i < len(args); i++ {
		a := args[i]

		switch {
		case a == "--clone":
			clone = true
		case a == "--at":
			if i+1 >= len(args) || args[i+1] == "" {
				failWith("--at requires a tag or commit", ExitError)
			}

			i++
			version = args[i]
		case arg == "":
			arg = a
		default:
			failWith("unexpected argument: "+a, ExitError)
		}
	}

	if arg == "" {
		failWith("usage: repos resolve <url|host/owner/repo|query> [--clone] [--at <version>]", ExitError)
	}

	result, code, err := resolve(parseResolveTarget(arg), clone)
	if err != nil {
		failWith(err.Error(), code)
	}

	if version != "" {
		result.Worktree, result.Version, code, err = checkoutVersion(result.RepoEntry, version)
		if err != nil {
			failWith(err.Error(), code)
		}
	}

	if jsonOutput {
		writeJSON(result)
		return
	}

	fmt.Println(cmp.Or(result.Worktree, result.FullPath))
}

// resolve finds target locally or, with clone, clones it. It answers the exit
// code that goes with its error.
func resolve(target resolveTarget, clone bool) (ResolveResult, int, error) {
	root := ReposRoot()

	if target.query != "" {
		found, err := findRepos(root, target.query, os.Stderr)
		if err != nil {
			return ResolveResult{}, ExitError, err
		}

		switch len(found) {
		case 0:
			return ResolveResult{}, ExitNotFound, fmt.Errorf("no local repo matching %q (give a URL or host/owner/repo to clone one)", target.query)
		case 1:
			return localResult(found[0]), ExitOK, nil
		default:
			return ResolveResult{}, ExitAmbiguous, fmt.Errorf("ambiguous query %q matches %d repos: %s", target.query, len(found), strings.Join(rels(found), ", "))
		}
	}

	rel := filepath.Join(target.host, target.owner, target.repo)
	if isGitRepo(filepath.Join(root, rel)) {
		return localResult(LocalRepo{Rel: rel, Dir: filepath.Join(root, rel)}), ExitOK, nil
	}

	if linked, ok := findLinked(target.host + "/" + target.owner + "/" + target.repo); ok {
		return localResult(linked), ExitOK, nil
	}

	url := target.url
	if url == "" {
		url = cloneURL(target.host, target.owner, target.repo, knownAccounts())
	}

	if !clone {
		return ResolveResult{}, ExitNotFound, fmt.Errorf("%s is not cloned (add --clone to clone %s)", rel, url)
	}

	cloned, err := cloneBare(url, "", false)
	if err != nil {
		return ResolveResult{}, ExitError, err
	}

	runHooksForEventTo("post-clone", []HookRepoInfo{{
		Path:   cloned.FullPath,
		Name:   target.repo,
		Host:   target.host,
		Owner:  target.owner,
		Branch: cloned.Branch,
	}}, os.Stderr)

	result := localResult(LocalRepo{Rel: rel, Dir: filepath.Join(root, rel)})
	result.Cloned = true
	result.CloneURL = url

	return result, ExitOK, nil
}

func localResult(r LocalRepo) ResolveResult {
	entry := repoEntryOf(r)

	return ResolveResult{
		RepoEntry: entry,
		Identity:  entry.Host + "/" + entry.Owner + "/" + entry.Repo,
		Local:     true,
	}
}

// knownAccounts answers gh's accounts, none when gh can't tell.
func knownAccounts() []ghAccount {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	accounts, err := ghAccounts(ctx)
	if err != nil {
		return nil
	}

	return accounts
}

// rels answers the host/owner/repo of each repo.
func rels(repos []LocalRepo) []string {
	out := make([]string, 0, len(repos))
	for _, r := range repos {
		out = append(out, r.Rel)
	}

	return out
}
