# Replace deprecated Homebrew formula publishing with Casks

> **Execution**: Use `/execute-task` to implement this plan. After implementation is complete, use `/review-task` to prepare and create the PR.

## Objective and completion boundary

Update `ww` release automation to publish the `ww` binary as a Homebrew Cask in the existing `yoskeoka/homebrew-ww` tap. Keep GitHub release assets, target platforms, release metadata, tap credentials, homepage, and description unchanged. The completed change removes GoReleaser's deprecated `brews` configuration and its deprecation notice.

The completion boundary is the `ww` repository's release configuration and its black-box release contract. The separate failing action step linked by the user is being fixed independently and is not part of this plan.

## References

- `.goreleaser.yaml:31-40` — current `brews` publisher, formula directory, and formula-specific `install` block.
- `docs/specs/release-versioning.md:41-51` — release automation contract; updated in this plan branch to name Homebrew Cask distribution.
- GoReleaser deprecation notice for `brews`: https://goreleaser.com/resources/deprecations/#brews — recommends `homebrew_casks`; Casks use the `Casks` directory by default and can declare installed binaries.
- GoReleaser Homebrew Casks configuration: https://goreleaser.com/customization/publish/homebrew_casks/ — documents the `homebrew_casks` publisher and `binaries` field.

## Change map

- (MODIFY) `.goreleaser.yaml` — replace `brews` with `homebrew_casks`, preserve the existing tap repository and metadata, use the default Casks directory, and declare `ww` as the installed binary instead of using the formula-only `install` DSL.
- (MODIFY) `docs/specs/release-versioning.md` — describe Cask publication to the existing tap. This black-box contract update is made before implementation.
- (DELETE) `docs/exec-plan/todo/0050-goreleaser-homebrew-casks.md` — remove this completed plan from the implementation branch after verification and PR preparation.

## Black-box contract

- A tagged release continues to publish the same four platform archives and GitHub Release.
- Homebrew distribution remains in `yoskeoka/homebrew-ww`, with the same homepage, description, and release credential.
- The tap receives a Cask that exposes the `ww` executable from the release archive.
- GoReleaser no longer emits the deprecation notice for `brews`.

## Addresses

N/A — no related local or external issue was provided.

## Subtasks and dependencies

1. Update `.goreleaser.yaml` to the current `homebrew_casks` schema while preserving unrelated release settings.
2. Run `goreleaser check` and confirm the config no longer reports the deprecated `brews` setting. Do not modify or attribute the independently tracked action error to this change.
3. Review the diff, remove this plan, prepare the implementation PR, and complete bounded latest-head follow-up.

There are no independent subtasks or parallel dependencies.

## Verification

- `goreleaser check` accepts the migrated configuration without a `brews` deprecation notice.
- Inspect the generated Cask with a local snapshot/dry-run if supported by the installed GoReleaser version, and confirm it references the `ww` binary and the existing tap.
- Run the repository's applicable non-AI quality gates and CI for the final PR; treat the user's independently tracked action error as outside this change.
