# 0049: Search workspace repositories in `ww cd`
> **Execution**: Use `/execute-task` to implement this plan. After implementation is complete, use `/review-task` to prepare and create the PR.

## Objective and completion boundary

Allow `ww cd <branch>` to find an existing worktree anywhere in a detected workspace when `--repo` is omitted. A unique match returns its path (or the matching `ww list` entry with `--json`); no match preserves the existing bounded retry and branch-not-found error; multiple matches produce an actionable ambiguity error listing repository names and suggesting `ww cd --repo <repo> <branch>`.

Keep explicit `--repo`, single-repository use, `ww cd` without a branch, and `ww create` behavior unchanged. Use Git's registered worktrees as the lookup source; independent clones under `.worktrees/` remain out of scope. Completion means the black-box contract is updated, implementation and regression coverage pass the verification below, and the implementation PR addresses the external issue. This plan PR only records the executable plan.

Addresses: https://github.com/yoskeoka/ww/issues/301

## References

- `cmd/ww/sub_cd.go:28-89` — `cdCmd` parses `--repo`, distinguishes named and no-argument lookup, and emits path or JSON output.
- `cmd/ww/sub_cd.go:91-121` — `findNamedWorktreeForOutput`, `findNamedWorktreeWithRetry`, and `isNamedWorktreeMiss` implement named lookup, JSON status calculation, and the bounded retry contract.
- `cmd/ww/helpers.go:25-38` — `managerForSelectedRepo` resolves an explicit workspace repository.
- `worktree/worktree.go:534-556` — `Manager.FindByName` normalizes branch names and performs the fast per-repository lookup.
- `worktree/worktree.go:852-876` — `listRepoFast` reads registered worktrees through Git for the fast lookup path.
- `workspace/workspace.go:24-36` — `Repo` and `Workspace.Repos` describe detected repositories available for workspace lookup.
- `docs/specs/shell-integration.md:29-42` — current named `ww cd` behavior contract to extend.
- `integration_test.go:1135-1148` — existing workspace-root `ww cd` integration coverage to extend alongside its neighboring tests.

## Change map

- (MODIFY) `docs/specs/shell-integration.md` — specify workspace-wide branch lookup, unique/ambiguous/no-match outcomes, and explicit `--repo` behavior.
- (MODIFY) `cmd/ww/sub_cd.go` — route named lookups without `--repo` through detected workspace repositories while preserving retry and output behavior.
- (MODIFY) `integration_test.go` — cover unique child-repository matches, duplicate matches including the current repository, absent branches, explicit disambiguation, and unique-match JSON output.

No ADR or `docs/project-plan.md` change is needed; this is a bounded CLI behavior fix within the existing workspace model.

## Black-box specification changes

Update the `ww cd <branch>` section in `docs/specs/shell-integration.md` so that:

1. In single-repository mode, omitted `--repo` continues to search the current repository. In workspace mode, omitted `--repo` searches every detected repository using registered Git worktrees.
2. One match returns the absolute path in text mode and the matching `ww list` entry in JSON mode. JSON status is calculated only after a unique match is known.
3. Multiple matches fail with an ambiguity error naming every matching repository and suggesting `ww cd --repo <repo> <branch>`.
4. No match retains the existing immediate lookup plus up to five 100ms retries, then returns `no worktree found for branch "<branch>"`. Non-miss repository lookup errors return immediately with repository context.
5. Supplying `--repo` limits the lookup to that repository. No-argument recency lookup and `ww create` retain their existing behavior. Independent clones under `.worktrees/` are not searched.

## Sub-tasks and dependencies

1. **Spec first** — update and review the `ww cd <branch>` contract in `docs/specs/shell-integration.md`.
2. **Lookup behavior** — in `cmd/ww/sub_cd.go`, scan all detected workspace repositories for named lookups only when workspace mode is active and `--repo` is omitted. Reuse branch normalization and the fast registered-worktree lookup. Collect all matches before deciding; return repository lookup failures immediately, return ambiguity for multiple matches, and use the existing retry helper for an all-repository miss. For `--json`, compute status only for the unique match.
3. **Regression coverage** — extend integration coverage for a unique child-repository match from the workspace root, duplicate branches (including a match in the current repository), a missing branch, successful `--repo` disambiguation, and JSON for a unique result.
4. **Verify and prepare the implementation PR** — run the verification below, resolve fixable workflow-linter findings, then remove this completed plan in the implementation branch when the PR is ready.

Tasks 1–3 are sequential because the spec precedes implementation, and tests validate the resulting behavior. No task needs parallel execution. The implementation PR should include `Closes https://github.com/yoskeoka/ww/issues/301`.

## Verification

- Focused integration tests for each lookup outcome above, including stdout/stderr and exit status for ambiguity and no-match cases.
- `make fmt`
- `make test-all`
- `make lint`
- `tools/workflow-lint.sh --mode=pre-push`
