package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ownersTTL is how long an account's search scope (its login and orgs) is cached.
const ownersTTL = 10 * time.Minute

// errUnsearchable is GitHub refusing a search scope: a user or org that has no
// repos the account may see.
var errUnsearchable = errors.New("github refused the search scope")

// ghAccount is one account the gh CLI is signed in to.
type ghAccount struct {
	Host        string `json:"host"`
	Login       string `json:"login"`
	GitProtocol string `json:"gitProtocol"`
	Active      bool   `json:"active"`
}

// key identifies the account in caches and messages.
func (a ghAccount) key() string { return a.Host + "/" + a.Login }

// RemoteRepo is a repository found on a GitHub host.
type RemoteRepo struct {
	Identity    string `json:"identity"`
	Host        string `json:"host"`
	Owner       string `json:"owner"`
	Repo        string `json:"repo"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
	Account     string `json:"account"`
}

// remoteSearcher searches the repos of every gh account's login and orgs.
type remoteSearcher struct {
	client *http.Client
	// apiBase is the REST API root for a host.
	apiBase func(host string) string
	// token is an account's OAuth token.
	token func(ctx context.Context, account ghAccount) (string, error)
	// cachePath is where search scopes are cached; empty disables the cache.
	cachePath string
	now       func() time.Time
}

// newRemoteSearcher answers a searcher backed by the gh CLI's accounts.
func newRemoteSearcher() *remoteSearcher {
	return &remoteSearcher{
		client:    &http.Client{Timeout: 20 * time.Second},
		apiBase:   githubAPIBase,
		token:     ghToken,
		cachePath: filepath.Join(homeDir(), ".cache", "repos", "search-scopes.json"),
		now:       time.Now,
	}
}

// accountError is a search failure on one account; the others still answer.
type accountError struct {
	Account string
	Err     error
}

// search answers up to limit repos per account matching query, deduplicated
// by identity in account order, plus each account's failure.
func (s *remoteSearcher) search(ctx context.Context, accounts []ghAccount, query string, limit int) ([]RemoteRepo, []accountError) {
	found := make([][]RemoteRepo, len(accounts))
	errs := make([]error, len(accounts))
	cache := &ownersCache{entries: s.readCache()}

	var wg sync.WaitGroup

	for i, account := range accounts {
		wg.Add(1)

		go func() {
			defer wg.Done()

			found[i], errs[i] = s.searchAccount(ctx, cache, account, query, limit)
		}()
	}

	wg.Wait()

	if cache.changed {
		s.writeCache(cache.entries)
	}

	var (
		repos    []RemoteRepo
		failures []accountError
	)

	seen := map[string]bool{}

	for i, account := range accounts {
		if errs[i] != nil {
			failures = append(failures, accountError{Account: account.key(), Err: errs[i]})
			continue
		}

		for _, repo := range found[i] {
			if !seen[repo.Identity] {
				seen[repo.Identity] = true
				repos = append(repos, repo)
			}
		}
	}

	return repos, failures
}

func (s *remoteSearcher) searchAccount(ctx context.Context, cache *ownersCache, account ghAccount, query string, limit int) ([]RemoteRepo, error) {
	token, err := s.token(ctx, account)
	if err != nil {
		return nil, err
	}

	scope, err := s.scope(ctx, cache, account, token)
	if err != nil || len(scope) == 0 {
		return nil, err
	}

	items, err := s.searchRepos(ctx, account, token, searchQuery(query, scope), limit)
	if err != nil {
		return nil, err
	}

	repos := make([]RemoteRepo, 0, len(items))

	for _, item := range items {
		owner, repo, ok := strings.Cut(item.FullName, "/")
		if !ok {
			continue
		}

		repos = append(repos, RemoteRepo{
			Identity:    account.Host + "/" + item.FullName,
			Host:        account.Host,
			Owner:       owner,
			Repo:        repo,
			Description: item.Description,
			Private:     item.Private,
			Account:     account.key(),
		})
	}

	return repos, nil
}

type searchItem struct {
	FullName    string `json:"full_name"`
	Description string `json:"description"`
	Private     bool   `json:"private"`
}

func (s *remoteSearcher) searchRepos(ctx context.Context, account ghAccount, token, q string, limit int) ([]searchItem, error) {
	var result struct {
		Items []searchItem `json:"items"`
	}

	path := "/search/repositories?" + url.Values{"q": {q}, "per_page": {strconv.Itoa(limit)}}.Encode()
	if err := s.get(ctx, account, token, path, &result); err != nil {
		return nil, err
	}

	return result.Items, nil
}

// searchQuery scopes query to the given qualifiers (user:… and org:…),
// forks included.
func searchQuery(query string, scope []string) string {
	terms := make([]string, 0, len(scope)+2)

	if q := strings.TrimSpace(query); q != "" {
		terms = append(terms, q)
	}

	terms = append(terms, scope...)

	return strings.Join(append(terms, "fork:true"), " ")
}

// ownersCache is the owners cache one search shares across its accounts.
type ownersCache struct {
	mu      sync.Mutex
	entries map[string]ownersEntry
	changed bool
}

// scope answers the qualifiers the account can search: user:<login>, then
// org:<org> per org, leaving out any GitHub refuses (a login or org with no
// repos the account may see). Cached for ownersTTL.
func (s *remoteSearcher) scope(ctx context.Context, cache *ownersCache, account ghAccount, token string) ([]string, error) {
	cache.mu.Lock()
	entry, ok := cache.entries[account.key()]
	cache.mu.Unlock()

	if ok && s.now().Sub(entry.At) < ownersTTL {
		return entry.Scope, nil
	}

	var orgs []struct {
		Login string `json:"login"`
	}

	if err := s.get(ctx, account, token, "/user/orgs?per_page=100", &orgs); err != nil {
		return nil, err
	}

	scope := []string{"user:" + account.Login}
	for _, org := range orgs {
		scope = append(scope, "org:"+org.Login)
	}

	scope, err := s.searchableScope(ctx, account, token, scope)
	if err != nil {
		return nil, err
	}

	cache.mu.Lock()
	cache.entries[account.key()] = ownersEntry{At: s.now(), Scope: scope}
	cache.changed = true
	cache.mu.Unlock()

	return scope, nil
}

// searchableScope keeps the qualifiers GitHub accepts in a search: all of
// them when it accepts them together, else each one it accepts alone.
func (s *remoteSearcher) searchableScope(ctx context.Context, account ghAccount, token string, scope []string) ([]string, error) {
	_, err := s.searchRepos(ctx, account, token, searchQuery("", scope), 1)
	if err == nil {
		return scope, nil
	}

	if !errors.Is(err, errUnsearchable) {
		return nil, err
	}

	var kept []string

	for _, qualifier := range scope {
		_, err := s.searchRepos(ctx, account, token, searchQuery("", []string{qualifier}), 1)

		switch {
		case err == nil:
			kept = append(kept, qualifier)
		case !errors.Is(err, errUnsearchable):
			return nil, err
		}
	}

	return kept, nil
}

type ownersEntry struct {
	At    time.Time `json:"at"`
	Scope []string  `json:"scope"`
}

// readCache answers the owners cache, empty when there is none or it is unreadable.
func (s *remoteSearcher) readCache() map[string]ownersEntry {
	cache := map[string]ownersEntry{}
	if s.cachePath == "" {
		return cache
	}

	data, err := os.ReadFile(s.cachePath)
	if err != nil {
		return cache
	}

	if err := json.Unmarshal(data, &cache); err != nil {
		return map[string]ownersEntry{}
	}

	return cache
}

// writeCache stores the owners cache best-effort: a failure only costs a refetch.
func (s *remoteSearcher) writeCache(cache map[string]ownersEntry) {
	if s.cachePath == "" {
		return
	}

	data, err := json.Marshal(cache)
	if err != nil {
		return
	}

	if err := os.MkdirAll(filepath.Dir(s.cachePath), 0o750); err != nil {
		return
	}

	_ = os.WriteFile(s.cachePath, data, 0o600)
}

func (s *remoteSearcher) get(ctx context.Context, account ghAccount, token, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.apiBase(account.Host)+path, http.NoBody)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("calling github api: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only response body

	if resp.StatusCode == http.StatusUnprocessableEntity {
		return errUnsearchable
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github api answered %s", resp.Status)
	}

	if err := json.NewDecoder(resp.Body).Decode(into); err != nil {
		return fmt.Errorf("decoding github api answer: %w", err)
	}

	return nil
}

// githubAPIBase is the REST API root of github.com or a GitHub Enterprise host.
func githubAPIBase(host string) string {
	if host == "github.com" {
		return "https://api.github.com"
	}

	return "https://" + host + "/api/v3"
}

// ghAccounts lists every account gh is signed in to, active ones first per
// host. It reads gh's hosts.yml (instant), falling back to `gh auth status`,
// which checks every token over the network.
func ghAccounts(ctx context.Context) ([]ghAccount, error) {
	if data, err := os.ReadFile(filepath.Join(ghConfigDir(), "hosts.yml")); err == nil {
		if accounts := parseGHHosts(string(data)); len(accounts) > 0 {
			return accounts, nil
		}
	}

	out, err := exec.CommandContext(ctx, "gh", "auth", "status", "--json", "hosts").Output()
	if err != nil {
		return nil, fmt.Errorf("listing gh accounts: %w", err)
	}

	return parseGHAccounts(out)
}

// parseGHAccounts reads `gh auth status --json hosts`, keeping signed-in
// accounts in host order, the active account of a host first.
func parseGHAccounts(data []byte) ([]ghAccount, error) {
	var status struct {
		Hosts map[string][]struct {
			ghAccount

			State string `json:"state"`
		} `json:"hosts"`
	}

	if err := json.Unmarshal(data, &status); err != nil {
		return nil, fmt.Errorf("decoding gh auth status: %w", err)
	}

	var accounts []ghAccount

	for _, host := range slices.Sorted(maps.Keys(status.Hosts)) {
		var perHost []ghAccount

		for _, entry := range status.Hosts[host] {
			if entry.State == "success" {
				perHost = append(perHost, entry.ghAccount)
			}
		}

		slices.SortStableFunc(perHost, func(a, b ghAccount) int { return boolOrder(a.Active, b.Active) })

		accounts = append(accounts, perHost...)
	}

	if len(accounts) == 0 {
		return nil, errors.New("gh is not signed in to any account")
	}

	return accounts, nil
}

// ghConfigDir is where gh keeps its config.
func ghConfigDir() string {
	if dir := os.Getenv("GH_CONFIG_DIR"); dir != "" {
		return dir
	}

	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "gh")
	}

	return filepath.Join(homeDir(), ".config", "gh")
}

// parseGHHosts reads the accounts in gh's hosts.yml, in its own fixed shape:
//
//	github.com:
//	    git_protocol: ssh
//	    users:
//	        octocat:
//	    user: octocat
//
// Hosts come sorted, each host's active account (`user:`) first.
func parseGHHosts(data string) []ghAccount {
	type hostEntry struct {
		protocol, active string
		users            []string
	}

	hosts := map[string]*hostEntry{}

	var (
		current *hostEntry
		inUsers bool
	)

	for line := range strings.SplitSeq(data, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		indent := len(line) - len(strings.TrimLeft(line, " "))
		key, value, _ := strings.Cut(trimmed, ":")
		value = strings.TrimSpace(value)

		switch {
		case indent == 0:
			current = &hostEntry{}
			hosts[key] = current
			inUsers = false
		case current == nil:
			continue
		case inUsers && indent > 4:
			current.users = append(current.users, key)
		default:
			inUsers = key == "users"

			switch key {
			case "git_protocol":
				current.protocol = value
			case "user":
				current.active = value
			}
		}
	}

	var accounts []ghAccount

	for _, host := range slices.Sorted(maps.Keys(hosts)) {
		entry := hosts[host]

		users := entry.users
		if len(users) == 0 && entry.active != "" {
			users = []string{entry.active}
		}

		slices.SortStableFunc(users, func(a, b string) int {
			return boolOrder(a == entry.active, b == entry.active)
		})

		for _, login := range users {
			accounts = append(accounts, ghAccount{Host: host, Login: login, GitProtocol: entry.protocol, Active: login == entry.active})
		}
	}

	return accounts
}

// boolOrder sorts true before false.
func boolOrder(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	default:
		return 1
	}
}

// ghToken answers an account's token from the gh CLI.
func ghToken(ctx context.Context, account ghAccount) (string, error) {
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", account.Host, "--user", account.Login).Output()
	if err != nil {
		return "", fmt.Errorf("reading gh token: %w", err)
	}

	return strings.TrimSpace(string(out)), nil
}

// cloneURL is the URL to clone identity (host/owner/repo) with, in the git
// protocol gh uses for its host (ssh when unknown).
func cloneURL(host, owner, repo string, accounts []ghAccount) string {
	for _, account := range accounts {
		if account.Host == host && account.GitProtocol == "https" {
			return fmt.Sprintf("https://%s/%s/%s.git", host, owner, repo)
		}
	}

	return fmt.Sprintf("git@%s:%s/%s.git", host, owner, repo)
}
