# Git Operations Specification

## Overview

`ww` wraps the `git` CLI for all git operations. All operations are performed by shelling out to `git`, not via a library. This maximizes compatibility with any git version and configuration.

## Prerequisites

`git` must be available in PATH. If not found, `ww` reports a clear error and exits.

## Main Working Tree Resolution

`ww` must always resolve back to the **main working tree** for path computations, regardless of which worktree the user is in. This is achieved via:

```
git rev-parse --path-format=absolute --git-common-dir
```

This returns the shared `.git` directory; its parent is the main working tree root. The repository name is derived from this path.

The same resolved main working tree root is also the stable anchor for global project-target matching. Global `[[projects]]` rules are evaluated against that main-root path, not against the current secondary worktree path.

## Workspace Member Validation

When validating whether an immediate child directory is a standalone workspace repository, `ww` uses git's resolved paths rather than trusting `.git` markers alone:

```text
git rev-parse --path-format=absolute --show-toplevel
git rev-parse --path-format=absolute --git-dir
git rev-parse --path-format=absolute --git-common-dir
```

A child counts as a standalone repository only when:

- the resolved top-level path matches the child directory
- the resolved git dir equals the resolved git common dir

This excludes linked worktree checkouts while still allowing valid standalone repositories whose git metadata is represented by a `.git` file rather than a `.git` directory.

## Operations

### Worktree Management

**Create worktree with new branch:**
```
git rev-parse --verify <base>^{commit}
git branch --no-track <branch> <complete-oid>
git worktree add <path> <branch>
```

The base is pinned to a complete commit OID and never becomes an upstream.
If upstream settings already exist for the new name, clear them before adding
the worktree; otherwise skip that config write.

Successful branch creation establishes ownership for failure recovery; an
existence difference alone does not.

On add failure, inspect the direct local
ref, complete OID, all registered worktrees, and the target path using Lstat.
Only an owned, unchanged, non-symbolic ref with no associated worktree or
remaining path may be removed, using an expected-OID conditional deletion:

```
git update-ref --no-deref -d refs/heads/<branch> <complete-oid>
```

Recheck worktree usage immediately before deletion.

Preserve state on inspection
or deletion errors and return the original error plus remaining/unknown state
and shell-quoted recovery guidance.

Branch creation failure and guess-remote
failure require the same diagnostics without automatic deletion.

Never remove
paths, prune worktrees, run remove hooks, or erase config sections during recovery.

The usage check and ref deletion are not one Git transaction; arbitrary external
checkouts are not fully excluded.

Hooks, submodules, fetch, and other Git side
effects remain environment-dependent; avoiding unnecessary upstream writes is
not a general guarantee of config-write or sandbox compatibility.

**Create worktree for existing branch:**
```
git worktree add <path> <branch>
```

**Create worktree from an existing remote branch via Git-native resolution:**
```
git fetch origin
git worktree add --guess-remote <path> <branch>
```

This path is opt-in through `ww create --guess-remote <branch>`. `ww` refreshes
`origin` first so a recently created remote branch can be resolved without a
manual fetch step. The checkout itself remains Git-driven; `ww` does not use
`gh`, PR APIs, or custom remote-branch resolution logic.

**List all worktrees (porcelain format):**
```
git worktree list --porcelain
```

Decode Git-quoted paths before comparing locations. If older Git emits a raw
line break that makes the record invalid, treat the listing as unknown and
preserve the branch.

The output is parsed into structured entries. The first entry is always the main working tree and is marked accordingly. Each entry contains: path, HEAD (abbreviated), branch name, bare flag, and main worktree flag.

**Remove worktree:**
```
git worktree remove <path>
```

Git refuses to move or remove working trees containing submodules and reports:

```text
fatal: working trees containing submodules cannot be moved or removed
```

`ww` identifies this specific refusal from Git's error output. A normal attempt
stops with guidance to check uncommitted changes and unsaved commits in the
parent worktree and submodules before retrying explicitly with `--keep-branch
--force` for the same target. Git may accept that retry or return another
refusal. The diagnostic also gives manual removal and prune commands and warns
that manual removal permanently deletes uncommitted work. `ww` performs no
automatic force retry or recursive deletion.

### Branch Operations

**Delete branch (safe):**
```
git branch -d <branch>
```

Uses `-d` (safe delete) to prevent deleting unmerged branches. If the branch has unmerged work, git refuses and the error is surfaced to the user.

**List merged branches:**
```
git branch --merged <base>
```

Returns the local branch names whose tips are reachable from `<base>`. `ww`
uses this as the fast path for `merged` detection.

When a local branch is not reported by `git branch --merged <base>`, `ww`
falls back to checking commit-level patch equivalence:

```
git cherry <base> <branch>
```

If every commit reported for `<branch>` is prefixed with `-`, `ww` treats the
branch as `merged` because the branch-intended commits are already present in
`<base>` through rebase, cherry-pick, or single-commit equivalence.

When commit-level patch equivalence is still false, `ww` checks whether the
branch's aggregate diff from its merge-base matches a single commit already on
`<base>` within the full range of commits reachable from the base but excluded
by the branch's merge-base. This covers the typical GitHub-style squash merge
that lands a multi-commit branch as one commit on the base branch. A failed
comparison returns an error without reporting partially classified worktrees
as cleanable. If neither fallback matches, the branch remains eligible for
`active` or `stale` status depending on tracking state.

**Check branch existence:**
```
git rev-parse --verify refs/heads/<branch>
```

**Read branch remote tracking:**
```
git config --null --get-regexp '^branch\..*\.remote$'
```

For status evaluation, `ww` reads configured branch-to-remote values once per
repository, then projects that metadata onto the local branches being listed.
The NUL-terminated, key/value output is parsed without whitespace-based field
splitting. A local branch without a configured remote is treated as having no
tracking remote. The configured remote name is independent of whether a merge
ref is configured.

**Check remote branch existence:**
```
git ls-remote --heads <remote> <branch>
```

The uncached status path may batch this operation as:

```
git ls-remote --heads <remote>
```

and checks matching `refs/heads/<branch>` output for each candidate. A
successful complete response may be reused for up to 30 seconds when a
credential-safe identity matches the repository common directory, remote name,
and effective configured remote URL values, and every currently requested
candidate is present in the cached positive set. A missing candidate always
requires a fresh complete query; absence and final status decisions are never
cached. Expired evidence is not used after a live-query failure, so the
existing error is preserved.

**Detect default branch:**
```
git symbolic-ref refs/remotes/origin/HEAD
```

Extracts the branch name (e.g., `refs/remotes/origin/main` → `origin/main`).

**Default base resolution order:**

1. Explicit `default_base` from config (authoritative).
2. `git symbolic-ref refs/remotes/origin/HEAD` (authoritative).
3. Heuristic fallback when `origin/HEAD` is unavailable:
   - Try `main`, then `master`.
   - If local `<candidate>` tracks `origin/<candidate>`, use `origin/<candidate>`.
   - Otherwise, if any local branch tracks `origin/<candidate>`, use `origin/<candidate>`.
   - Otherwise, if `git ls-remote --heads origin <candidate>` reports the branch exists, use `origin/<candidate>`.
4. If none succeed, base detection fails.

When base detection fails, `ww list` and `ww clean` degrade gracefully: all worktrees are still listed; the main worktree (and branchless/detached entries) remain `active`, while status classification for non-main branch worktrees is skipped and they receive `unknown(base-detect-failed)` instead of `merged`/`stale`. The `ww create` command still requires a resolvable base and returns an error if detection fails.

When heuristic fallback succeeds, `ww list` and `ww clean` use the resolved base exactly like an authoritative base. Status classification still produces normal `active` / `merged` / `stale` values, and `status_detail=heuristic-base` is attached to each listed worktree entry to show that the base came from the heuristic path rather than `default_base` or `origin/HEAD`.

Commands that require a base branch, such as `ww create` for a new branch, must make unresolved base failures actionable. The error must state that no explicit `default_base` is configured, `origin/HEAD` could not be used, and heuristic fallback could not find a usable `origin/main` or `origin/master`. It must also tell the operator to set `default_base` in `.ww.toml` or repair the remote default branch with `git remote set-head origin --auto` when the remote exposes a default branch. The underlying Git failure must remain available in the message or error chain for debugging.

### Other

**Fetch from origin:**
```
git fetch origin
```

When `ww create --guess-remote <branch>` is used, this fetch happens
immediately before `git worktree add --guess-remote ...`.

If `git worktree add --guess-remote` fails because the installed Git does not
support that flag, `ww` must return an actionable error that:

- includes the original Git error text
- tells the user to upgrade Git
- includes a manual fallback command of the form:

```text
git worktree add -b <branch> --track <path> origin/<branch>
```

If Git checkout fails after the fetch, `ww` must surface an
actionable error identifying the checkout failure and diagnosing remaining state
after refreshing `origin`. The message should preserve the underlying Git error
for debugging and note the supported limitation that Git-native guessing depends
on a same-named matching remote branch being resolvable by Git.

## Error Handling

All git errors include:
- The git command that was run
- The stderr output from git

Errors are wrapped with context to make debugging straightforward.

When `git` is not found in PATH, the error message must clearly state that git is required rather than showing a raw exec error.

## 時間ベース stale 判定（FR-23）



1. 起点は各 worktree の HEAD commit の **committer timestamp**。author date、ファイル mtime、アクセス時刻、worktree 作成日時ではない。
2. `現在時刻 - committer timestamp >= N × 24時間` なら閾値到達。タイムゾーンや暦日切替に依存させない。
3. 同一 list/clean snapshot では共通の現在時刻を使用し、境界の前後を決定的に検証可能にする。日数換算で overflow させない。
4. main worktree、解決された base branch、bare、branchless/detached entry は時間 stale にしない。base branch が secondary worktree にあっても同じ。
5. `merged` は従来どおり `stale` に優先する。未統合の local-only branch や remote が現存する branch も時間条件で stale にできる。
6. 既存の remote 消失 stale は時間設定の有無にかかわらず維持する。`--stale-days 0` は remote 判定を無効化しない。
7. base 判定不能時の `unknown(base-detect-failed)` は維持し、時間だけで clean 対象へ昇格させない。
8. 必要な timestamp の Git 取得/解析が失敗した場合は文脈付きエラーで列挙を失敗させ、削除を始めない。日時不明を古い値として扱わない。未来時刻は時間 stale にしない。
9. 時間判定無効時は timestamp 取得を追加しない。既存の remote cache は時間 stale を妨げず、時刻や最終 status を永続キャッシュしない。

`status` は既存の `active/merged/stale/unknown` を維持する。
時間理由と remote 理由を区別する additive JSON フィールド `stale_reason` を追加し、
時間条件に到達した `stale` では `time`、remote 消失だけなら `remote` を返す。
両方成立時は `time` とし dirty policy も時間経過に基づいて適用する。
stale 以外では省略する。既存 `status_detail=heuristic-base` はそのまま維持する。
text の STATUS 表示は既存形式のままとし、JSON と内部 snapshot で理由を保持する。
# Restricted worktree checkout

Configured checkout exclusions apply to new, existing and guessed remote
branches before their first checkout. The worktree's sparse configuration must
be isolated from existing worktrees; configurations that cannot be isolated
must fail before checkout. Git metadata and configuration remain necessary.
