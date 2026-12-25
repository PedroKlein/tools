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

// runResolve answers where a repo lives locally, cloning it with --clone.
func runResolve(args []string) {
	var arg string

	clone := false

	for _, a := range args {
		switch {
		case a == "--clone":
			clone = true
		case arg == "":
			arg = a
		default:
			failWith("unexpected argument: "+a, ExitError)
		}
	}

	if arg == "" {
		failWith("usage: repos resolve <url|host/owner/repo|query> [--clone]", ExitError)
	}

	result, code, err := resolve(parseResolveTarget(arg), clone)
	if err != nil {
		failWith(err.Error(), code)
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
		paths, err := ListRepos(root, target.query)
		if err != nil {
			return ResolveResult{}, ExitError, err
		}

		switch len(paths) {
		case 0:
			return ResolveResult{}, ExitNotFound, fmt.Errorf("no local repo matching %q (give a URL or host/owner/repo to clone one)", target.query)
		case 1:
			return localResult(root, paths[0]), ExitOK, nil
		default:
			return ResolveResult{}, ExitAmbiguous, fmt.Errorf("ambiguous query %q matches %d repos: %s", target.query, len(paths), strings.Join(paths, ", "))
		}
	}

	rel := filepath.Join(target.host, target.owner, target.repo)
	if isGitRepo(filepath.Join(root, rel)) {
		return localResult(root, rel), ExitOK, nil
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

	result := localResult(root, rel)
	result.Cloned = true
	result.CloneURL = url

	return result, ExitOK, nil
}

func localResult(root, rel string) ResolveResult {
	entry := NewRepoEntry(root, rel)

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
