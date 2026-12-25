package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseGHHosts(t *testing.T) {
	data := `github.concur.com:
    git_protocol: ssh
    users:
        I572543:
    user: I572543
github.com:
    git_protocol: ssh
    users:
        pedro-klein_sap:
        PedroKlein:
    user: PedroKlein
legacy.example.com:
    git_protocol: https
    user: solo
`

	got := parseGHHosts(data)
	want := []ghAccount{
		{Host: "github.com", Login: "PedroKlein", GitProtocol: "ssh", Active: true},
		{Host: "github.com", Login: "pedro-klein_sap", GitProtocol: "ssh"},
		{Host: "github.concur.com", Login: "I572543", GitProtocol: "ssh", Active: true},
		{Host: "legacy.example.com", Login: "solo", GitProtocol: "https", Active: true},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseGHHosts:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseGHAccounts(t *testing.T) {
	data := `{"hosts":{
		"github.com":[
			{"state":"success","active":false,"host":"github.com","login":"second","gitProtocol":"ssh"},
			{"state":"success","active":true,"host":"github.com","login":"first","gitProtocol":"ssh"},
			{"state":"error","active":false,"host":"github.com","login":"expired","gitProtocol":"ssh"}
		],
		"ghe.example.com":[{"state":"success","active":true,"host":"ghe.example.com","login":"me","gitProtocol":"https"}]
	}}`

	got, err := parseGHAccounts([]byte(data))
	if err != nil {
		t.Fatal(err)
	}

	want := []ghAccount{
		{Host: "ghe.example.com", Login: "me", GitProtocol: "https", Active: true},
		{Host: "github.com", Login: "first", GitProtocol: "ssh", Active: true},
		{Host: "github.com", Login: "second", GitProtocol: "ssh"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseGHAccounts:\n got %+v\nwant %+v", got, want)
	}

	if _, err := parseGHAccounts([]byte(`{"hosts":{}}`)); err == nil {
		t.Fatal("no accounts: want an error")
	}
}

func TestSearchQuery(t *testing.T) {
	tests := []struct {
		name  string
		query string
		scope []string
		want  string
	}{
		{name: "login and orgs", query: "pi", scope: []string{"user:me", "org:org1"}, want: "pi user:me org:org1 fork:true"},
		{name: "empty query", query: "  ", scope: []string{"user:me"}, want: "user:me fork:true"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := searchQuery(tt.query, tt.scope); got != tt.want {
				t.Fatalf("searchQuery = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCloneURL(t *testing.T) {
	accounts := []ghAccount{
		{Host: "github.com", GitProtocol: "ssh"},
		{Host: "ghe.example.com", GitProtocol: "https"},
	}

	tests := []struct{ host, want string }{
		{host: "github.com", want: "git@github.com:o/r.git"},
		{host: "ghe.example.com", want: "https://ghe.example.com/o/r.git"},
		{host: "unknown.example.com", want: "git@unknown.example.com:o/r.git"},
	}

	for _, tt := range tests {
		if got := cloneURL(tt.host, "o", "r", accounts); got != tt.want {
			t.Errorf("cloneURL(%s) = %q, want %q", tt.host, got, tt.want)
		}
	}
}

// fakeGitHub answers /user/orgs and /search/repositories, refusing (422) any
// search naming an owner in refused, and counts the calls by path.
func fakeGitHub(t *testing.T, orgs []string, refused map[string]bool) (*httptest.Server, map[string]int) {
	t.Helper()

	calls := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls[r.URL.Path]++

		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch r.URL.Path {
		case "/user/orgs":
			out := make([]map[string]string, 0, len(orgs))
			for _, org := range orgs {
				out = append(out, map[string]string{"login": org})
			}

			_ = json.NewEncoder(w).Encode(out)
		case "/search/repositories":
			var items []map[string]any

			for term := range strings.FieldsSeq(r.URL.Query().Get("q")) {
				_, owner, ok := strings.Cut(term, ":")
				if !ok || strings.HasPrefix(term, "fork:") {
					continue
				}

				if refused[owner] {
					w.WriteHeader(http.StatusUnprocessableEntity)
					return
				}

				items = append(items, map[string]any{"full_name": owner + "/repo", "description": "of " + owner, "private": owner != "me"})
			}

			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv, calls
}

func testSearcher(srv *httptest.Server, cachePath string) *remoteSearcher {
	return &remoteSearcher{
		client:    srv.Client(),
		apiBase:   func(string) string { return srv.URL },
		token:     func(context.Context, ghAccount) (string, error) { return "token", nil },
		cachePath: cachePath,
		now:       func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
	}
}

func TestRemoteSearcherScopesToLoginAndOrgs(t *testing.T) {
	srv, calls := fakeGitHub(t, []string{"org1"}, nil)
	cachePath := filepath.Join(t.TempDir(), "scopes.json")
	s := testSearcher(srv, cachePath)
	accounts := []ghAccount{{Host: "github.com", Login: "me"}}

	repos, failures := s.search(context.Background(), accounts, "pi", 10)
	if len(failures) > 0 {
		t.Fatalf("failures: %+v", failures)
	}

	got := make([]string, 0, len(repos))
	for _, r := range repos {
		got = append(got, r.Identity)
	}

	if want := []string{"github.com/me/repo", "github.com/org1/repo"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("identities = %v, want %v", got, want)
	}

	if repos[1].Account != "github.com/me" || !repos[1].Private || repos[1].Description != "of org1" {
		t.Fatalf("remote repo fields: %+v", repos[1])
	}

	// A second search within the TTL reuses the cached owners.
	s.search(context.Background(), accounts, "pi", 10)

	if calls["/user/orgs"] != 1 {
		t.Fatalf("/user/orgs called %d times, want 1 (scope cached)", calls["/user/orgs"])
	}
}

func TestRemoteSearcherDropsOwnersGitHubRefuses(t *testing.T) {
	srv, _ := fakeGitHub(t, []string{"good", "empty-org"}, map[string]bool{"me": true, "empty-org": true})
	cachePath := filepath.Join(t.TempDir(), "scopes.json")
	s := testSearcher(srv, cachePath)

	repos, failures := s.search(context.Background(), []ghAccount{{Host: "github.com", Login: "me"}}, "", 10)
	if len(failures) > 0 {
		t.Fatalf("failures: %+v", failures)
	}

	if len(repos) != 1 || repos[0].Identity != "github.com/good/repo" {
		t.Fatalf("repos = %+v, want only good/repo", repos)
	}

	data, err := os.ReadFile(cachePath) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}

	var cache map[string]ownersEntry
	if err := json.Unmarshal(data, &cache); err != nil {
		t.Fatal(err)
	}

	if got := cache["github.com/me"].Scope; !reflect.DeepEqual(got, []string{"org:good"}) {
		t.Fatalf("cached scope = %v, want [org:good]", got)
	}
}

func TestRemoteSearcherReportsFailingAccounts(t *testing.T) {
	srv, _ := fakeGitHub(t, nil, nil)
	s := testSearcher(srv, "")
	s.token = func(_ context.Context, a ghAccount) (string, error) {
		if a.Login == "broken" {
			return "wrong", nil
		}

		return "token", nil
	}

	accounts := []ghAccount{{Host: "github.com", Login: "broken"}, {Host: "github.com", Login: "me"}}

	repos, failures := s.search(context.Background(), accounts, "", 10)
	if len(failures) != 1 || failures[0].Account != "github.com/broken" {
		t.Fatalf("failures = %+v, want github.com/broken", failures)
	}

	if len(repos) != 1 || repos[0].Identity != "github.com/me/repo" {
		t.Fatalf("repos = %+v, want me/repo from the working account", repos)
	}
}
