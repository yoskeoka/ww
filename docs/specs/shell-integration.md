# Shell Integration Specification

## Overview

Phase 3 shell integration adds explicit path-printing interfaces for shell navigation. The `ww` binary never changes the parent shell's current working directory directly. Instead, it prints absolute paths that shell wrappers or command substitution can consume.

## Contract

- Path-oriented success output goes to `stdout`.
- Human-readable context, warnings, and errors go to `stderr`.
- Successful path output is absolute, undecorated, and newline-terminated.
- JSON output takes precedence over text-mode path-only output when `--json` is set.

## `ww cd`

`ww cd` resolves a worktree path for navigation without mutating shell state.

- Use `ww cd` when the target worktree already exists and you want its path.
- Use `cd "$(ww create -q <branch>)"` when you want to create and enter a new
  worktree in one step.

### `ww cd`

- Resolves the most recently created secondary worktree for the target repository.
- Recency is determined by the `mtime` of directories under `.git/worktrees/` in the target repository's main working tree.
- The main worktree is never returned by no-argument mode because it has no `.git/worktrees/<name>/` admin directory.
- If no secondary worktrees exist, the command exits non-zero and prints `no secondary worktrees found` to `stderr`.

### `ww cd <branch>`

- Resolves the registered Git worktree for the specified branch.
- In single-repository mode, searches the current repository.
- In workspace mode, when `--repo` is omitted, searches every detected workspace repository before deciding the result. Independent clones under `.worktrees/` are outside this lookup.
- If exactly one workspace repository contains the branch, returns that worktree path. With `--json`, returns the matching `ww list` entry and computes its status only after the unique repository is known.
- If multiple workspace repositories contain the branch, exits non-zero with an ambiguity error that lists the matching repository names and suggests `ww cd --repo <repo> <branch>`.
- If `--repo <name>` is supplied, searches only the selected repository using the existing workspace-repo selection rules.
- `refs/heads/<branch>` and `<branch>` are treated as the same branch name.
- Performs an immediate lookup first, then retries up to 5 additional times with 100ms intervals when no repository contains the branch. In workspace mode, each attempt searches all detected workspace repositories.
- If a repository lookup fails for a reason other than no matching worktree, returns that repository error immediately.
- Preserves the existing `no worktree found for branch "<branch>"` error after the bounded retry budget is exhausted.
- Does not apply the retry contract to no-argument recency lookup.
- If no matching worktree exists, the command exits non-zero and prints `no worktree found for branch "<branch>"` to `stderr`.

### `ww cd --json`

- Returns the resolved worktree as one JSON object, using the same fields as `ww list` for that worktree entry.

### `ww cd --repo <name>`

- Reuses the same workspace-repo selection rules as `ww create` and `ww remove`.

## `ww create -q` / `--quiet`

`ww create -q <branch>` suppresses human-readable success output and prints only the created worktree path to `stdout`.

- This is intended for shell composition such as `cd "$(ww create -q feat/x)"`.
- This is the preferred built-in create-and-enter pattern; `ww cd` is for
  reopening an existing worktree later.
- In quiet mode, human-oriented progress is not printed to `stdout`.
- If create-time hooks run in quiet mode, their output is routed to `stderr` so `stdout` remains path-only.
- With `--dry-run`, quiet mode prints the path that would be created.
- With `--json`, JSON output takes precedence over quiet text mode.
- With `--sandbox` in single-repo mode and no explicit `worktree_dir`, quiet mode prints the repo-local `.worktrees` path, e.g. `/path/to/repo/.worktrees/repo@feat-my-branch`.

## Supported Shell Patterns

### Wrapper Function

```sh
wcd() {
  cd "$(ww cd "$@")"
}
```

### Command Substitution

```sh
cd "$(ww create -q feat/my-branch)"
```

### Open Existing Worktree

```sh
cd "$(ww cd feat/my-branch)"
```

## Non-Goals

- `ww` does not directly mutate the parent shell's cwd.
- Shell completion, aliases, and prompt integration are outside this spec.
