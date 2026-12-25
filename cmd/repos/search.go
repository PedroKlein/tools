package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"
)

// defaultSearchLimit is how many remote repos each account answers.
const defaultSearchLimit = 10

// SearchEntry is one repo `repos search` found, local or remote.
type SearchEntry struct {
	Identity    string `json:"identity"`
	Host        string `json:"host"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	Description string `json:"description"`
	Local       bool   `json:"local"`
	// FullPath and Worktree are set for local repos (see RepoEntry).
	FullPath string `json:"fullPath,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	// Linked is set for a local repo `repos link` added.
	Linked bool `json:"linked,omitempty"`
	// Private and Account are set for repos found remotely.
	Private bool   `json:"private"`
	Account string `json:"account,omitempty"`
}

type searchOptions struct {
	query  string
	remote bool
	limit  int
}

func parseSearchArgs(args []string) (searchOptions, error) {
	opts := searchOptions{limit: defaultSearchLimit}

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-r", "--remote":
			opts.remote = true
		case "-n", "--limit":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s requires a number", args[i])
			}

			i++

			limit, err := strconv.Atoi(args[i])
			if err != nil || limit < 1 || limit > 100 {
				return opts, fmt.Errorf("limit must be 1 to 100, got %q", args[i])
			}

			opts.limit = limit
		default:
			if opts.query != "" {
				return opts, fmt.Errorf("unexpected argument: %s", args[i])
			}

			opts.query = args[i]
		}
	}

	return opts, nil
}

// runSearch lists local repos matching a query and, with --remote, the
// matching repos of every gh account's login and orgs.
func runSearch(args []string) {
	opts, err := parseSearchArgs(args)
	if err != nil {
		failWith(err.Error()+"\nusage: repos search [<query>] [--remote] [--limit n]", ExitError)
	}

	root := ReposRoot()

	found, err := findRepos(root, opts.query, os.Stderr)
	if err != nil {
		failWith(err.Error(), ExitError)
	}

	locals := make([]RepoEntry, 0, len(found))
	for _, r := range found {
		locals = append(locals, repoEntryOf(r))
	}

	var remotes []RemoteRepo

	if opts.remote {
		remotes = searchRemote(opts)
	}

	entries := mergeSearch(locals, remotes)

	if jsonOutput {
		writeJSON(entries)
		return
	}

	for _, e := range entries {
		switch {
		case e.Local:
			fmt.Printf("%s\t(local)\n", e.Identity)
		default:
			fmt.Printf("%s\t%s\n", e.Identity, e.Description)
		}
	}
}

// searchRemote searches every gh account, reporting failing accounts on stderr.
func searchRemote(opts searchOptions) []RemoteRepo {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	accounts, err := ghAccounts(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: remote search skipped: %v\n", err)
		return nil
	}

	remotes, failures := newRemoteSearcher().search(ctx, accounts, opts.query, opts.limit)
	for _, f := range failures {
		fmt.Fprintf(os.Stderr, "warning: searching %s: %v\n", f.Account, f.Err)
	}

	return remotes
}

// mergeSearch answers local repos first, then remote ones not already local;
// a local repo the remote search also found takes its description.
func mergeSearch(locals []RepoEntry, remotes []RemoteRepo) []SearchEntry {
	entries := make([]SearchEntry, 0, len(locals)+len(remotes))
	index := map[string]int{}

	for _, l := range locals {
		identity := l.Host + "/" + l.Owner + "/" + l.Repo
		index[identity] = len(entries)
		entries = append(entries, SearchEntry{
			Identity: identity,
			Host:     l.Host,
			Owner:    l.Owner,
			Repo:     l.Repo,
			Local:    true,
			FullPath: l.FullPath,
			Worktree: l.Worktree,
			Linked:   l.Linked,
		})
	}

	for _, r := range remotes {
		if i, ok := index[r.Identity]; ok {
			entries[i].Description = r.Description
			entries[i].Private = r.Private
			entries[i].Account = r.Account

			continue
		}

		index[r.Identity] = len(entries)
		entries = append(entries, SearchEntry{
			Identity:    r.Identity,
			Host:        r.Host,
			Owner:       r.Owner,
			Repo:        r.Repo,
			Description: r.Description,
			Private:     r.Private,
			Account:     r.Account,
		})
	}

	return entries
}

// failWith reports msg in the current output mode and exits with code.
func failWith(msg string, code int) {
	if jsonOutput {
		writeJSONError(msg, code)
	}

	fmt.Fprintf(os.Stderr, "error: %s\n", msg)
	os.Exit(code)
}
