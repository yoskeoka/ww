# CLI Commands Specification

## Overview

`ww` is a git worktree manager CLI. It uses a subcommand dispatch pattern with POSIX-style `--flag` syntax.

## Prerequisites

- `git` must be available in PATH. If not found, `ww` exits with a clear error: `git not found in PATH`.
- Workspace-sensitive commands use the nearest containing workspace root selected by the workspace discovery algorithm.
- When sandbox mode is enabled with `--sandbox` or `sandbox = true`, workspace-sensitive commands only use the current-directory workspace root or the current repository. Parent/grandparent containing workspace detection and parent-based sibling scans are skipped.
- Commands load configuration from the user-owned global config path first, then overlay any repo-local `.ww.toml` discovered for the active repository. When `--repo <name>` selects a workspace child repository, that child repository becomes the active repository for config discovery and project matching. Repo-local values replace same-key global values completely, including arrays and hook strings.
- If a config layer selects `materialization_profile`, `ww` expands that named global profile into resolved `copy_files`, `symlink_files`, and `post_create_hook` values before command execution. Invalid profile references or invalid same-layer profile/direct-field combinations fail config loading before the command runs.
- Detected workspace repositories are limited to real child repo roots. Immediate child symlinks, linked worktree checkouts, and helper directories with stray `.git` markers are excluded from workspace membership.
- `ww` may be started from a non-git workspace root. `ww list` and `ww clean` work there without extra flags. `ww create` and `ww remove` require `--repo <name>` from that location; without it they exit with: `repo selection is not supported from a non-git workspace root`.
- If the current directory is neither a git repository nor a detected workspace root, `ww` exits with: `not a git repository`.

When run from a secondary worktree, `ww` resolves back to the main working tree for all path computations. This means all commands work identically regardless of which worktree the user is in.

## Global Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--json` | bool | false | Output NDJSON (one JSON object per line) |
| `--dry-run` | bool | false | Show planned actions without executing |
| `--sandbox` | bool | false | Constrain workspace/config discovery and single-repo worktree defaults to the current sandbox boundary |
| `--version` | bool | false | Print version and exit |

## Help Output Contract

`ww --help` must keep a compact lifecycle-oriented overview near the CLI entry
point so first-time users can discover the default worktree flow without
opening the README or workflow docs.

- The top-level help output must include, in this order:
  - usage
  - command list
  - a short `Basic flow:` section
  - an `Examples:` section
  - global flags
- The `Basic flow:` section must cover:
  - `ww list` for browsing existing worktrees
  - `cd "$(ww create -q ...)"` for create-and-enter
  - `ww cd` for opening an existing worktree path
  - `ww clean` for cleanup
- The `Examples:` section must include concrete examples for:
  - `cd "$(ww create -q feat/my-feature)"`
  - `ww cd feat/my-feature`
  - `ww create --repo backend feat/my-feature`
- `ww create --help` must explicitly describe `-q` / `--quiet` as the
  preferred path-only mode for the create-and-enter shell pattern
  `cd "$(ww create -q ...)"`.
- `ww cd --help` must explicitly describe `ww cd` as the existing-worktree
  path resolver and redirect create-and-enter usage to
  `cd "$(ww create -q ...)"`.

## Commands

### `ww create [--guess-remote] <branch>`

Create a new worktree for the given branch.

The built-in help for `ww create` must preserve the create-vs-cd role split:

- `ww create <branch>` creates the worktree
- `ww create -q <branch>` is the preferred path-only form for
  `cd "$(ww create -q <branch>)"`
- `ww cd` remains the command for opening an existing worktree path later

**Behavior:**
1. Resolve the target repository:
   - If `--repo <name>` is omitted, use the current repository exactly as in Phase 1.
   - If `--repo <name>` is provided, require detected workspace mode, find the matching entry in the workspace child repo list by directory name, and operate on that repository.
   - If `--repo` is provided outside workspace mode, return an error: `--repo can only be used inside a detected workspace`.
   - In sandbox mode, `--repo` is allowed only when the current directory itself is detected as a workspace root. From inside a child repository, sandbox mode resolves only that repository, so `--repo` returns: `--repo can only be used inside a detected workspace`.
   - If `--repo` names no detected repository, return an error: `repo "<name>" not found in workspace`.
2. If a worktree directory already exists at the target path, return an error: `worktree already exists at <path>`.
3. If the branch already exists locally: add a worktree that checks out the existing local branch. This takes precedence over `--guess-remote`.
4. If `--guess-remote` is set and the branch does not exist locally:
   - refresh `origin` before checkout so recently created remote branches can be resolved without a manual fetch step
   - ask Git to resolve and check out an existing remote branch with the same branch name using `git worktree add --guess-remote`
   - if checkout fails, preserve the original error and diagnose remaining branch, worktree, and path state; a matching remote branch must exist and be resolvable by Git
   - if the installed Git does not support `git worktree add --guess-remote`, surface the original Git error, tell the user to upgrade Git, and include a manual `git worktree add -b <branch> --track <path> origin/<branch>` fallback
5. Otherwise: create a new branch from `default_base` (config), `origin/HEAD`, or the heuristic `origin/main` / `origin/master` fallback and add a worktree for it.
   - the created local branch must not keep an upstream that points at the base branch used only for branch creation
   - example: if `ww create feat/x` creates `feat/x` from `origin/main`, the new local `feat/x` branch must end up with no upstream instead of tracking `origin/main`
6. After worktree creation, copy files listed in `copy_files` config.
7. Create symlinks for files listed in `symlink_files` config.
8. Run lifecycle hooks in this order:
   - run `pre_create_hook` before any worktree mutation
   - run `post_create_hook` after materialization
   - `pre_create_hook` runs from the repository root; `post_create_hook` runs from the new worktree directory
   - hook failures print a warning to `stderr` and do not stop creation
   - hook environments include `WW_BRANCH`, `WW_REPO_NAME`, `WW_WORKTREE_PATH`, and `WW_WORKTREE_INDEX`
   - in text mode, print `Running pre_create_hook: <command>` and `Running post_create_hook: <command>` immediately before streaming each hook's own output

For `--repo <name>` in workspace mode, the config used for steps 6-8 must be resolved against the selected repository's main worktree root, not against the current workspace-root directory.

If no base can be resolved for a new branch, the command must return an actionable error. The error must explain that no explicit `default_base` is configured, `origin/HEAD` could not be used, and heuristic fallback could not find a usable `origin/main` or `origin/master`. It must include both supported remediation paths: set `default_base` in `.ww.toml`, or run `git remote set-head origin --auto` when the remote exposes a default branch.

**Create failure recovery:**

Normal new-branch creation pins the base commit and creates the branch without
tracking configuration before adding its worktree. A remote base with a locked
repository config can therefore succeed when no other operation needs that config.

If stale upstream settings remain for a name whose branch ref is absent, clear
them before attaching the new worktree. This case requires a config write.
If that cleanup fails, apply the same owned-branch recovery checks.

If add fails, return exit 1 and preserve the original Git error.

Roll back only
a branch whose creation command succeeded in this invocation, whose direct
(non-symbolic) local ref still equals its complete creation OID, and which has
neither a registered worktree (at any path) nor a remaining target path.

Recheck worktree usage immediately before conditional ref deletion. A missing
ref needs no deletion. This permits retrying the same name as a new branch.

Preserve existing or concurrently created branches, updated or symbolic refs,
registered worktrees, remaining paths (including symlinks), and any state that
cannot be inspected.

Failed branch creation and failed guess-remote checkout
also receive diagnostics, but never establish ownership for automatic deletion.

Deletion failures are reported alongside the original error. Diagnostics distinguish
absent, remaining, and unknown state, name the repository, branch, and target path,
and provide shell-quoted inspection and state-appropriate recovery commands.

No automatic path removal, worktree removal, prune, or remove hooks occur.

In all output modes, including quiet and JSON, failure diagnostics go to stderr
and stdout contains no success path or success JSON.

Failed add skips materialization and post-create hooks.

Dry-run leaves refs, config, and worktrees intact. It skips hooks, fetch, and
rollback.

These rules apply only to create.

**Worktree path:** mode-dependent default, or explicit `worktree_dir` override. Slashes in branch names are replaced with `-`.
In workspace mode with `--repo`, the default path remains centralized at `<workspace_root>/.worktrees/<repo>@<branch>`.
In sandbox single-repo mode, the default path is repo-local: `<repo_root>/.worktrees/<repo>@<branch>`.

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--guess-remote` | bool | false | Refresh `origin` and ask Git to check out an existing remote branch with the same name instead of creating a new branch |
| `--repo` | string | empty | Target a detected workspace repository by name instead of the current repo |
| `-q`, `--quiet` | bool | false | Suppress human-readable output and print only the created worktree path on `stdout` |
| `--dry-run` | bool | false | Show planned actions without executing |
| `--json` | bool | false | Output NDJSON (one JSON object per line) |

**Output (text):**
```text
Running post_create_hook: npm install
Created worktree at /path/to/repo@branch (branch: feat/my-feature)
```

**Output (quiet text):**
```text
/path/to/repo@branch
```

**Output (JSON):**
```json
{"path":"/path/to/repo@branch","branch":"feat/my-feature","created":true,"base":"origin/main"}
```

**Dry-run output (text):**
```text
Would create worktree at /path/to/repo@branch (branch: feat/my-feature, base: origin/main)
Would copy: .env, .vscode/settings.json
Would symlink: node_modules
Would run post_create_hook: npm install
```

**Dry-run output (quiet text):**
```text
/path/to/repo@branch
```

**Exit codes:** 0 on success, 1 on error.

### `ww hook replay [--repo <name>] [--dry-run] [<branch>]`

Replay post-create materialization for an existing worktree. This is an
explicit, human-triggered recovery command for setup that could not complete
when the worktree was created in a restricted sandbox. It never creates,
removes, checks out, or changes branches.

**Target resolution:**

1. With no branch argument and no `--repo`, use the current directory's
   registered worktree. The command may be run from the worktree itself or a
   descendant directory. The main worktree is not a valid replay target.
2. With a branch argument, resolve the existing worktree for that branch in
   the current repository. The worktree must already be registered with Git.
3. With `--repo <name>`, require workspace mode and resolve the branch in the
   selected repository using that repository's effective config. From a
   workspace root, the branch argument is required because there is no current
   worktree target.
4. If the target does not exist, is the main worktree, or is not registered,
   return an actionable error and do not run any materialization action.

At replay time, reload the selected repository's effective configuration,
including repo-local overrides and materialization profiles. Only
`copy_files`, `symlink_files`, and `post_create_hook` are replayed;
`pre_create_hook`, `pre_remove_hook`, and `post_remove_hook` are never run.
Actions use the same source roots, hook working directory, and hook environment
as `ww create`. Copy and symlink failures remain warnings; post-create hook
failures remain warnings and do not make the command fail.

With `--dry-run`, print the planned copy, symlink, and post-create hook actions
without touching the filesystem or running the hook. Without it, execute the
same actions against the existing worktree. Re-running is intentionally
stateless: the current effective configuration is used and no replay manifest
is written.

**Flags:**

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--repo` | string | empty | Target a detected workspace repository by name |
| `--dry-run` | bool | false | Show replay actions without executing them |
| `--json` | bool | false | Output one JSON result object |

**Output (text):**
```text
Would copy: .env
Would symlink: node_modules
Would run post_create_hook: make setup
```

After execution, the command prints:
```text
Replayed post-create materialization at /path/to/repo@branch (branch: feat/my-feature)
```

The command is intentionally available as a standard non-interactive command;
`ww i` does not add a separate replay flow. Interactive users can confirm the
same target and actions by running `ww hook replay --dry-run`, then execute the
command explicitly. This preserves the interactive-mode rule that guided flows
remain thin orchestration over standard commands.

### `ww cd [branch]`

Print the absolute path of a worktree for shell navigation.

The built-in help for `ww cd` must describe it as the existing-worktree path
resolver, not the primary create-and-enter entry point.

**Behavior:**
1. Resolve the target repository:
   - If `--repo <name>` is omitted, use the current repository exactly as in Phase 1.
   - If `--repo <name>` is provided, require detected workspace mode, find the matching entry in the workspace child repo list by directory name, and operate on that repository.
   - If `--repo` is provided outside workspace mode, return an error: `--repo can only be used inside a detected workspace`.
   - In sandbox mode, `--repo` is allowed only when the current directory itself is detected as a workspace root.
   - If `--repo` names no detected repository, return an error: `repo "<name>" not found in workspace`.
2. If no branch argument is provided, resolve the most recently created secondary worktree for the target repository.
3. If a branch argument is provided, match it against worktree branch names. `refs/heads/<branch>` and `<branch>` are treated as equivalent.
4. Named lookup uses a bounded just-created retry contract:
   - perform the normal immediate lookup first
   - if the named worktree is still missing, retry up to 5 additional times with 100ms intervals
   - preserve the existing named-miss error text after the retry budget is exhausted
   - do not apply this retry to no-argument recency lookup
5. On success in text mode, print only the absolute path to `stdout`, terminated by a newline.
6. If no matching secondary worktree exists, return an error:
   - no-argument mode: `no secondary worktrees found`
   - named mode: `no worktree found for branch "<branch>"`

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--repo` | string | empty | Target a detected workspace repository by name instead of the current repo |
| `--json` | bool | false | Output a single JSON object describing the resolved worktree |

**Output (text):**
```text
/path/to/repo@feat-my-feature
```

**Output (JSON):**
```json
{"repo":"repo","path":"/path/to/repo@feat-my-feature","branch":"feat/my-feature","head":"abc1234","status":"active"}
```

**Exit codes:** 0 on success, 1 on error.

### `ww i`

Start the interactive-mode entry point.

Interactive mode is an alternate human input surface over existing `ww`
commands. It must not introduce unique executable behavior. Any interactive
action that changes git state, filesystem state, or selected output must have a
non-interactive `ww` command equivalent.

**Behavior:**
1. Reject `--json` immediately with:
   `interactive mode does not support --json; use standard ww commands for machine-readable output`
2. Require an interactive terminal for both prompt input and prompt rendering.
   The foundation implementation uses `stdin` for input and `stderr` for
   prompts, menus, context, placeholder guidance, and human-readable errors.
   If either stream is not a TTY, return:
   `interactive mode requires a TTY on stdin and stderr; use standard ww commands and see ww --help`
3. Resolve the current repo/workspace context using the same workspace
   detection and repo resolution rules as the non-interactive CLI. No separate
   workspace model exists for `ww i`.
4. Render an overview screen before prompting for an action. The overview
   includes:
   - detected mode: `single-repo` or `workspace`
   - current repo root or workspace root
   - repo list when in workspace mode
5. Prompt for one top-level action. The fixed MVP action set is:
   - `create`
   - `list`
   - `clean`
   - `quit`
6. Top-level dispatch behavior:
   - `quit`: exit successfully without writing to `stdout`
   - `create`: enter the interactive create flow
   - `list`: enter the interactive worktree browser
   - `clean`: enter the interactive clean flow
7. `list` flow behavior:
   - build candidates from the same worktree/status data source used by
     `ww list`
   - show worktrees, not repos, and render each candidate with repo, branch,
     status, shortened path, and a main-worktree marker when applicable
   - support case-insensitive filtering across repo, branch, status text, and
     full path
   - use keyboard-first prompt controls; at minimum arrow keys / `j` / `k`
     navigate the selector and `q` exits the interactive session
   - after selection, offer `open`, `remove`, or `back`
   - for main worktrees, omit `remove` and allow only `open` or `back`
8. `open` behavior:
   - equivalent to `ww cd [--repo <repo>] <branch>`
   - print exactly the selected absolute path plus a trailing newline to
     `stdout`
   - keep prompts, menus, and other human-readable context on `stderr`
   - exit successfully immediately after printing the path
9. `remove` behavior:
   - equivalent to `ww remove [--repo <repo>] <branch>`
   - show a preview and require confirmation before deletion
   - on success, print human-readable removal output to `stderr`
   - after a successful deletion, return to the interactive list browser
10. `create` flow behavior:
   - remain expressible as `ww create [--repo <repo>] <branch>`
   - in workspace mode, prompt for a repo before prompting for branch
   - in single-repo mode, skip repo selection
   - show a pre-execution preview containing repo context when relevant,
     branch, target path, branch/base behavior, copy actions, symlink actions,
     and configured lifecycle hook information
   - require explicit confirmation before execution
   - on success, print the same human-readable success line as default
     `ww create` to `stderr`
   - after success or cancellation, return to the top-level action menu
11. `clean` flow behavior:
   - derive cleanable targets from the same status computation used by
     `ww list --cleanable`
   - in workspace mode, show a repo summary that includes repos with zero
     cleanable worktrees
   - offer exactly two execution choices mapping directly to `ww clean` and
     `ww clean --force`
   - show the detailed clean target list before final confirmation
   - require explicit confirmation before execution
   - on success, print human-readable removal output to `stderr`
   - if no cleanable worktrees exist, print a short message to `stderr` and
     return to the top-level menu without prompting for execution mode
   - after success or cancellation, return to the top-level action menu

**Parity rule:**
- `create` flow mutations must remain expressible as
  `ww create [--repo <repo>] <branch>`
- `list` flow data must remain expressible as `ww list` / `ww list --cleanable`
- `open` from interactive list flow must remain expressible as
  `ww cd [--repo <repo>] <branch>`
- `remove` from interactive list flow must remain expressible as
  `ww remove [--repo <repo>] <branch>`
- `clean` flow mutations must remain expressible as `ww clean` or
  `ww clean --force`

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--json` | bool | false | Rejected. Interactive mode must direct machine-readable use cases to standard non-interactive commands |

**Output (stderr):**
```text
Interactive mode
Mode: workspace
Root: /path/to/workspace
Repos:
  - repo1
  - repo2

Select action [create/list/clean/quit]:
```

**Create success output (stderr):**
```text
Created worktree at /path/to/workspace/.worktrees/repo1@feat-branch (branch: feat/branch)
```

**Clean no-op output (stderr):**
```text
No cleanable worktrees found.
```

**List flow path result (stdout):**
```text
/path/to/workspace/.worktrees/repo@feat-branch
```

**Exit codes:** 0 on successful quit/help, 1 on invalid flags, TTY precondition failures, or other errors.

### `ww list`

List all worktrees for the current repository, including the main working tree.

The main working tree (the original repo checkout) is always included and marked with `(main worktree)` in text output or `"main":true` in JSON output. This distinguishes it from secondary worktrees created by `ww create`.

In workspace mode, `ww list` includes worktrees from every detected repository. When run from a non-git workspace root, it still lists the workspace repositories.

Note: `ww list` shows **worktrees**, not branches. Branches that do not have an associated worktree are not shown. Use `git branch` to see all branches.

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--cleanable` | bool | false | Show only worktrees with `merged` or `stale` status |
| `--stale-days` | integer | config or 0 | Elapsed days since HEAD committer time; explicit 0 disables time detection |

**Status values:**
| Status | Meaning |
|--------|---------|
| `active` | Main worktree, or a branch that is neither merged nor stale |
| `merged` | Branch changes are already integrated into the resolved base branch by direct merge, by commit-equivalent rebase/cherry-pick, or by a squash merge that lands the branch diff as a single base commit |
| `stale` | Unmerged branch whose remote branch is gone or whose HEAD commit reached the configured stale age |
| `unknown` | Base branch could not be determined; status classification was skipped |

When the base branch is resolved heuristically according to [git-operations.md](git-operations.md), `ww list` still emits normal `active` / `merged` / `stale` statuses. In text output, those render as `active(heuristic-base)`, `merged(heuristic-base)`, or `stale(heuristic-base)`. In JSON output, the `status` value remains `active`, `merged`, or `stale`, and `status_detail=heuristic-base` is emitted separately for every listed worktree entry.

When the base branch cannot be resolved at all (no `default_base` config, `origin/HEAD` detection fails, and heuristic fallback fails), all non-main worktrees that have an associated branch receive `unknown` status with a `status_detail` field indicating the reason (e.g., `base-detect-failed`). Worktrees without an associated branch (for example, detached HEAD entries where `branch` is absent from `git worktree list --porcelain`) remain `active`.

History length does not limit integration detection. The same status rules apply
to branches with shared or different merge-bases, including in workspace lists.

In text output, any non-empty `status_detail` renders as `<status>(<detail>)`. In JSON output, `status` and `status_detail` are emitted as separate fields.

`--cleanable` and `ww clean` only act on `merged` and `stale` worktrees. `unknown` worktrees are never eligible for cleanup. A branch can be `merged` even when `git branch --merged <base>` does not report it, as long as the branch-intended changes are already present in the resolved base branch according to the Git detection contract in [git-operations.md](git-operations.md). Local-only branches without integrated changes remain `active` unless they reach the configured time threshold.

Remote branch presence used to distinguish `active` from `stale` may be served
from a recent positive-only cache entry for up to 30 seconds. Therefore a
remote deletion can conservatively leave a worktree `active` temporarily unless the time threshold is reached, but
it must never be classified as `stale` or become cleanable because of cached
absence. A missing candidate, expired entry, changed remote identity, invalid
cache, or live-query failure follows the live/error behavior in
[git-operations.md](git-operations.md).

**Output (text):**
```text
PATH                                  BRANCH              HEAD     STATUS
/path/to/repo (main worktree)        main                abc1234  active
/path/to/repo@feat-auth              feat/auth           def5678  merged
```

**Output (workspace mode text):**
```text
REPO  PATH                                  BRANCH              HEAD     STATUS
ww    /path/to/workspace/.worktrees/ww@feat  feat                abc1234  active
ai    /path/to/workspace/.worktrees/ai@done  done                def5678  stale
```

**Output (JSON, NDJSON):**
```json
{"repo":"repo","path":"/path/to/repo","branch":"main","head":"abc1234","main":true,"status":"active"}
{"repo":"repo","path":"/path/to/repo@feat-auth","branch":"feat/auth","head":"def5678","status":"merged"}
```

**Output when base branch is unknown (text):**
```text
PATH                                  BRANCH              HEAD     STATUS
/path/to/repo (main worktree)        main                abc1234  active
/path/to/repo@feat-auth              feat/auth           def5678  unknown(base-detect-failed)
```

**Output when base branch is unknown (JSON):**
```json
{"repo":"repo","path":"/path/to/repo","branch":"main","head":"abc1234","main":true,"status":"active"}
{"repo":"repo","path":"/path/to/repo@feat-auth","branch":"feat/auth","head":"def5678","status":"unknown","status_detail":"base-detect-failed"}
```

**Output when base branch is resolved heuristically (JSON):**
```json
{"repo":"repo","path":"/path/to/repo","branch":"main","head":"abc1234","main":true,"status":"active","status_detail":"heuristic-base"}
{"repo":"repo","path":"/path/to/repo@feat-auth","branch":"feat/auth","head":"def5678","status":"merged","status_detail":"heuristic-base"}
```

**Output when base branch is resolved heuristically (text):**
```text
PATH                                  BRANCH              HEAD     STATUS
/path/to/repo (main worktree)        main                abc1234  active(heuristic-base)
/path/to/repo@feat-auth              feat/auth           def5678  merged(heuristic-base)
```

### `ww remove <branch>`

Remove the worktree for the given branch and optionally delete the branch.

**Behavior:**
1. Resolve the target repository:
   - If `--repo <name>` is omitted, use the current repository exactly as in Phase 1.
   - If `--repo <name>` is provided, require detected workspace mode, find the matching entry in the workspace child repo list by directory name, and operate on that repository.
   - If `--repo` is provided outside workspace mode, return an error: `--repo can only be used inside a detected workspace`.
   - If `--repo` names no detected repository, return an error: `repo "<name>" not found in workspace`.
2. Look up the branch in `git worktree list` output. If no worktree entry exists for the branch, return an error: `no worktree found for branch "<branch>"`.
3. If the matching entry is the main worktree (`Main == true`), reject with error: `cannot remove the main worktree`.
4. Run `pre_remove_hook` before removing the worktree. After the worktree is removed and branch cleanup has been attempted, run `post_remove_hook`.
   - `pre_remove_hook` runs from the worktree directory; `post_remove_hook` runs from the repository root
   - hook failures print a warning to `stderr` and do not stop removal
   - hook environments include `WW_BRANCH`, `WW_REPO_NAME`, `WW_WORKTREE_PATH`, and `WW_WORKTREE_INDEX`
5. Remove the git worktree using the path from the worktree list entry.
6. Attempt to delete the branch unless `--keep-branch` is set. By default this uses a safe delete (`git branch -d`). When `--force` is set, it uses a force delete (`git branch -D`) to match the forced worktree removal behavior.
7. If safe branch deletion fails (for example, because the branch is not fully merged or is the current branch of the main worktree), print a warning and continue; in this case, the branch is not deleted.
8. If Git refuses worktree removal because the target contains submodules, exit non-zero and show the target path. After a normal removal attempt, warn the user to check the parent worktree and its submodules for uncommitted changes and commits that have not been saved elsewhere. Then show an explicit `ww remove --keep-branch --force <branch>` retry, including `--repo <name>` for a workspace child and shell-quoting the arguments. Preserve an explicit global `--sandbox` flag in the example. After a forced attempt fails, omit the retry. In either case, warn that manual directory removal permanently deletes uncommitted work and show commands equivalent to `rm -rf -- <worktree-path>` followed by `git worktree prune` from the repository.

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--repo` | string | empty | Target a detected workspace repository by name instead of the current repo |
| `--force` | bool | false | Force removal even if the worktree is dirty and force-delete the branch (`git worktree remove --force` + `git branch -D`) |
| `--keep-branch` | bool | false | Do not delete the branch after removing the worktree |
| `--dry-run` | bool | false | Show planned actions without executing |
| `--json` | bool | false | Output NDJSON (one JSON object per line) |

**Output (text):**
```text
Removed worktree at /path/to/repo@branch
Deleted branch feat/my-feature
```

**Output (JSON):**
```json
{"path":"/path/to/repo@branch","branch":"feat/my-feature","removed":true,"branch_deleted":true}
```

If safe branch deletion fails, JSON output includes `"branch_deleted":false` and a `branch_error` field with the git error message.

When `--force` is used and branch deletion succeeds, JSON output still reports `"branch_deleted":true`; there is no separate field indicating whether safe or forced deletion was used.

Submodule-containing worktree removal failures remain command errors in `--json` mode. The current command-level failure path may emit the diagnostic as a non-JSON error rather than a success object.

**Exit codes:** 0 on success, 1 on error.

### `ww clean`

Remove all cleanable worktrees for the current repository or detected workspace.

Cleanable worktrees are those whose `STATUS` is `merged` or `stale` in `ww list`.
Main worktrees and `active` worktrees are never removed by this command.
This includes worktrees whose branches were integrated into the resolved base branch according to the `merged` status contract above, even if the local branch has no tracking remote.

In workspace mode, `ww clean` operates across all detected repositories. When run
from a non-git workspace root, it still cleans the workspace repositories.

**Behavior:**
1. List worktrees and determine their status using the same rules as `ww list`.
2. Filter to worktrees with status `merged` or `stale`.
3. For each cleanable worktree, remove the git worktree and delete the local branch.
4. If safe branch deletion fails for a worktree, print a warning in text mode or include `branch_error` in JSON output, then continue. This does not make the command fail by itself.
5. If one worktree fails to remove, report that failure, continue processing the remaining cleanable worktrees, and exit non-zero after all attempts complete.
6. If there are no cleanable worktrees, exit successfully with no output.
7. If a cleanable worktree cannot be removed because it contains submodules, report the same guided remediation as `ww remove` for that worktree, continue processing later cleanable worktrees, and exit non-zero after all attempts complete. In `--json` mode, the per-worktree result remains an error result with the diagnostic in the `error` field.

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--stale-days` | integer | config or 0 | Same threshold override as list, including explicit 0 |
| `--force` | bool | false | Force removal even if the worktree is dirty and force-delete the branch (`git worktree remove --force` + `git branch -D`) |
| `--dry-run` | bool | false | Show planned actions without executing |
| `--json` | bool | false | Output NDJSON (one JSON object per line) |

**Output (text):**
```text
Removed worktree at /path/to/repo@feat-old
Deleted branch feat/old
Removed worktree at /path/to/repo@feat-stale
Deleted branch feat/stale
```

**Dry-run output (text):**
```text
Would remove worktree at /path/to/repo@feat-old
Would delete branch feat/old
Would remove worktree at /path/to/repo@feat-stale
Would delete branch feat/stale
```

**Output (JSON, NDJSON):**
```json
{"repo":"repo","path":"/path/to/repo@feat-old","branch":"feat/old","status":"merged","removed":true,"branch_deleted":true}
{"repo":"repo","path":"/path/to/repo@feat-stale","branch":"feat/stale","status":"stale","removed":true,"branch_deleted":false,"branch_error":"git branch -d feat/stale: ..."}
```

**Failure output (JSON, NDJSON):**
```json
{"repo":"repo","path":"/path/to/repo@feat-dirty","branch":"feat/dirty","status":"stale","removed":false,"branch_deleted":false,"error":"removing worktree: ..."}
```

**Exit codes:** 0 when all cleanable worktrees are processed successfully or none exist, 1 if any cleanable worktree fails.

### `ww version`

Print version information and exit.

Tagged release builds print the SemVer tag. Untagged builds print a dev identifier plus the short commit hash.

**Flags:**
| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--json` | bool | false | Output JSON |

**Output (text, tagged release build):**
```text
ww version v0.3.0
```

**Output (text, dev build):**
```text
ww version dev+abc1234
```

**Output (JSON, tagged release build):**
```json
{"version":"v0.3.0","commit":"abc1234"}
```

**Output (JSON, dev build):**
```json
{"version":"dev","commit":"abc1234"}
```

## 時間ベース stale 判定（FR-23）



| 候補と指定 | worktree 削除 | ローカル branch 削除 |
| --- | --- | --- |
| 時間理由の stale、`stale_remove_dirty` 未設定/true | dirty でも削除 | 従来の安全な `-d`。失敗なら branch を残して警告 |
| 時間理由の stale、`stale_remove_dirty = false` | dirty なら保護 | 従来どおり |
| merged、または remote 理由だけの stale | 従来の dirty 保護 | 従来どおり |
| 明示 `--force`（または対話の既存 force 選択） | dirty でも削除 | 従来の `-D` |

時間ベースの dirty 削除は branch 強制削除を許可しない。
明示 force の意味・外部ライブラリ利用者の既存挙動は維持する。
時間理由・各 repo の policy を preview、JSON 結果、実削除、対話 snapshot の経路で保持する。
`ww clean --dry-run` はファイルや branch を消さず、dirty を消す予定であることを表示する。
対話 clean の最終確認でも dirty 削除の有効状態が分かるようにし、新しい承認段階は増やさない。
submodule 削除エラーの既存案内は維持し、Git が拒否した場合の再帰削除は導入しない。


`ww list`、`ww clean`、`ww i` は `--stale-days N` を受け付ける。
明示 0 は時間判定を無効にする。status は merged を優先し、時間条件の stale は
JSON `stale_reason=time`、remote 消失だけなら `remote` とする。stale 以外は省略する。
一覧の STATUS text は変えない。設定と時刻の詳細は configuration/git-operations を参照。

Clean JSON always includes `remove_dirty` with the effective policy (including explicit force), even on errors and dry-run. List JSON includes `remove_dirty=true` for time-stale entries whose configured policy permits dirty removal.
# Restricted checkout

When `checkout_exclude` is configured, create excludes the specified tracked
paths from the first checkout. Dry-run describes the patterns and planned
checkout without changing state. A failed setup or checkout reports the stage,
original error, remaining state and recovery guidance; registered worktrees
and state of uncertain ownership are preserved. Copy, symlink and post-create
actions run only after checkout succeeds.
