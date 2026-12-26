# repos

Git repo manager that organizes repositories in a canonical
`host/owner/repo` layout using bare clones with worktrees.

## Configuration

| Setting | Default | Description |
|---------|---------|-------------|
| `REPOS_ROOT` env var | `~/Dev` | Root directory for all managed repos |
| `~/.config/repos/hooks.json` | (none) | Lifecycle hooks definition |
| `$XDG_CONFIG_HOME/repos/linked.json` | (none) | Checkouts added with `repos link` (`~/.config` when unset) |

No config file required. Works with defaults out of the box.

## Usage

```bash
repos clone <url>             # Bare clone + default branch worktree
repos list [query]            # List managed and linked repos (case-insensitive substring match)
repos info <query>            # Show details (remote, branches, worktrees, dirty status)
repos path <query>            # Print absolute path (for scripting)
repos search [query] [-r]     # Find local repos; -r also searches GitHub
repos resolve <url|id|query>  # Where a repo lives; --clone clones it when missing
repos audit [query]           # Check for dirty worktrees / unpushed branches
repos sync [query]            # Fetch + fast-forward default branch
repos tidy [query]            # Fix stale HEAD refs, prune stale worktrees
repos wt [branch]             # Context-aware worktree create/list/remove
repos open [query]            # Open or focus a Herdr workspace
repos browse [query]          # Open repo URL in browser
repos exec <query> -- <cmd>   # Run command across matching repos
repos export [-o file]        # Export all repos to JSON manifest
repos import <file>           # Clone repos from JSON manifest
repos migrate [path]          # Convert existing repo to canonical layout
repos hook <list|add|rm>      # Manage lifecycle hooks
repos rm <query>              # Remove repo (with confirmation)
repos link <path>             # Add a checkout outside REPOS_ROOT, named by its origin
repos unlink <query|path>     # Forget a linked checkout (the folder stays)
```

All read commands support `--json` for structured output.

## Finding and resolving repos

`repos search` lists the local repos matching a query. With `-r`/`--remote` it
also searches GitHub: for every account `gh` is signed in to (read from gh's
`hosts.yml`, inactive accounts included), the repos of the account's login and
its orgs, forks included, up to `-n` (default 10) per account. Local repos come
first; a remote match already cloned is shown once, as local. Logins and orgs
GitHub refuses to search (no repos the account may see) are dropped, and each
account's search scope is cached for ten minutes in
`~/.cache/repos/search-scopes.json`. An account that fails is reported on
stderr; the others still answer.

`repos resolve` takes a clone URL, an identity (`host/owner/repo`) or a local
query, and prints the folder to work in (the default branch's worktree). With
`--json` it prints the repo's `list` entry plus `identity`, `local`, `cloned`
and `cloneUrl`. A repo that isn't cloned exits 3, unless `--clone` clones it;
an identity is cloned over the git protocol gh uses for its host.

`repos resolve <repo> --at <version>` prints a folder with the repo's code at a
tag (`1.2.0` also finds `v1.2.0`) or commit, for reading: a detached worktree
`@<tag>` next to the branches' folders, added on first use. When no tag fits,
the error names the tags that hold the version, such as a monorepo's
`name@1.2.0`. A flat or linked checkout can't take one.

`repos list --json` entries carry `defaultBranch` (origin/HEAD) and `worktree`:
the default branch's worktree of a bare repo (empty when missing), the repo
itself when flat.

## Linked checkouts

`repos link <path>` adds a git checkout that lives outside `REPOS_ROOT`, such
as `~/dotfiles`, without moving it. Its identity (`host/owner/repo`) comes from
its `origin` remote; a subfolder links the checkout it belongs to. The entry
is kept in `linked.json` (path written with `~` when under `$HOME`):

```json
[{ "path": "~/dotfiles", "identity": "github.com/PedroKlein/dotfiles" }]
```

`link` refuses a folder that isn't a git checkout, has no `origin`, lies inside
`REPOS_ROOT`, or whose identity is already cloned under `REPOS_ROOT` or linked
elsewhere. Linking the same folder again changes nothing.

A linked repo answers `list`, `search`, `resolve`, `path`, `info`, `sync`,
`audit`, `exec`, `open` and `browse` like a managed one: its `path` is the
identity, `fullPath` and `worktree` are the checkout, `bare` is false,
`defaultBranch` is its origin/HEAD, and JSON entries carry `"linked": true`.
`resolve host/owner/repo` answers a linked identity without cloning.

`migrate`, `tidy`, `rm` and `wt` never move, delete or add worktrees to a
linked checkout; they refuse it (`tidy` with a query skips linked matches
and refuses when only linked ones match). `repos unlink <query|path>` forgets
the entry and leaves the folder alone.

A linked folder that is gone (or whose identity was later cloned under
`REPOS_ROOT`) is skipped with a warning on stderr, never in `--json` output;
`repos unlink` it to silence the warning.

## Exit Codes

| Code | Meaning |
|------|---------|
| 0 | Success |
| 1 | Error |
| 2 | Ambiguous query (multiple matches) |
| 3 | Not found |

## Directory Layout

After cloning, repos are stored as bare git repositories with worktrees:

```
$REPOS_ROOT/
├── github.com/
│   ├── owner/
│   │   └── repo/            # bare git repo (HEAD, objects, refs)
│   │       ├── main/        # default branch worktree
│   │       └── feature-x/   # additional worktree
│   └── another-org/
│       └── project/
└── gitlab.com/
    └── team/
        └── service/
```

This layout:
- Avoids remote URL collisions (same repo name, different hosts/owners)
- Supports multiple worktrees per repo without separate clones
- Works with any git host (GitHub, GitLab, Bitbucket, self-hosted)

## Worktrees

`repos wt` is context-aware (detects current repo from CWD):

```bash
repos wt                    # List worktrees for current repo
repos wt feature-auth       # Create worktree (prints path to stdout)
cd $(repos wt feature-auth) # Create and cd in one step
repos wt -d feature-auth    # Remove worktree
```

Use `-r <query>` to target a different repo than the current CWD.

## Opening repositories

`repos open` creates a focused Herdr workspace rooted at the default worktree. It uses the canonical `host/owner/repo` path as the workspace label, so repositories with the same name remain distinct. If that workspace already exists, it focuses it instead.

```bash
repos open myproject
repos open myproject --json
```

## Hooks

Lifecycle hooks fire after operations. Defined in `~/.config/repos/hooks.json`:

```json
{
  "post-clone": ["~/.config/repos/hooks/setup.sh"],
  "post-sync": [],
  "post-tidy": []
}
```

Hook scripts receive context via environment variables:

| Variable | Example |
|----------|---------|
| `REPO_HOST` | `github.com` |
| `REPO_OWNER` | `PedroKlein` |
| `REPO_NAME` | `tools` |
| `REPO_PATH` | `/home/user/Dev/github.com/PedroKlein/tools` |

## Shell Integration

```bash
# Fuzzy cd into any managed repo
rcd() { cd "$(repos list --json | jq -r '.[].path' | fzf)" }

# Direct path access for scripting
cd $(repos path myproject)

# Audit all repos before EOD
repos audit
```
