# 長い履歴での ww list の遅延と submodule 作業ツリー削除時の案内を改善する
> **Execution**: Use `/execute-task` to implement this plan. After implementation is complete, use `/review-task` to prepare and create the PR.

## 目的と完了条件

Addresses: N/A（起点は issue ではなく https://github.com/yoskeoka/vibe-coding-workspace/pull/202 ）

0.5.5 で約40秒無出力のまま中断した一覧取得と、AI Arena の作業ツリー削除時に手動削除しか案内されなかった件を独立に扱う。長い履歴でも正しい一覧を短時間で取得でき、Git が通常削除を拒否した際に利用者がブランチを残して再試行できること。両方の検証後に親リポジトリから該当記録を削除する。リリースや既存作業ツリーの削除は対象外。

## 参照と変更範囲（ww 186e49e）

- (MODIFY) `docs/specs/cli-commands.md:420-444,506-525,567-573` list、remove、clean の出力と失敗時の契約。抽出条件・順序・NDJSON 形式を維持する。
- (MODIFY) `docs/specs/git-operations.md:118-129,150-166` submodule 拒否時の復旧手順と統合判定。履歴の打ち切りで判定を変えない。
- (MODIFY) `docs/specs/testing.md:18-22` 既存の patch-heavy 計測に長い履歴・異なる分岐点での比較手順を追加する。
- (MODIFY) `git/git.go:276-378` Runner.PatchEquivalentBranches、branchSquashEquivalent、basePatchIDs。削除エラー識別は同 :557-575 の WorktreeRemove、IsWorktreeRemoveSubmoduleError を参照。
- (MODIFY) `worktree/worktree.go:995-1060,1096-1108` Manager.Remove、submoduleWorktreeRemoveError、shellQuotePOSIX。一覧の入口は `cmd/ww/sub_list.go:13-55` listCmd と `worktree/worktree.go:508-533` Manager.List。
- (MODIFY) `git/git_test.go`、`worktree/worktree_test.go`、`integration_test.go`。既存の TestCleanContinuesAfterSubmoduleRemovalFailure (:830)、addCommittedSubmodule 等 (:1829-1903)、TestRemoveForceSubmoduleWorktreeReportsGuidedRemediation (:2229)、TestListCleanableIncludesPatchEquivalentMergedBranches (:2864) を利用する。
- (NEW) 上記テスト内に長い履歴の回帰ケースと通常拒否から明示的な再試行までのケースを追加。新規の永続ファイルなし。
- (DELETE) 実装 PR 準備時に本計画。別 PR で親の `docs/specs/ww-dogfooding-workflow.md:119-140` のうち #202 由来の記録を削除する。

## 作業順序と検証

1. `fix/submodule-worktree-operations` で現行 main のバイナリを保存し、変更前の測定を行う。次の A/B は各仕様を先に更新して独立に進められる。Git 書き込みは直列化する。
2. A 一覧。親ルートで 0.5.5 の `GIT_TRACE` に6秒の中断まで show と patch-id の反復を確認した。#202 の原因は未確定。親と子から外部制限60秒で計測し、リポジトリ別の Git 起動数・時間、終了状態を採取する。使い捨ての複数 repo に base 1,000 コミットと分岐点を共有する枝・異なる枝を作り、未統合と squash 統合を混在させる。支配的な処理を特定し、再現しなければ実測した条件に合わせて fixture を修正する。
   - basePatchIDs の反復が支配的なら、範囲ごとに Git のパッチをまとめて処理し、コミットごとのプロセス起動を解消する。範囲外の一致を混入させず、空・merge・binary・改名・途中失敗を旧処理と比較する。失敗時の部分結果で clean 対象を増やさない。他の原因なら根拠を残し、範囲変更が必要なら計画を再検討する。
   - 同一環境で各3回の中央値と起動数を記録。長い履歴で中央値を半分以下にし、親の一覧が30秒以内に完了することを確認する。旧版中断時は下限値と明記。通常、--json、--cleanable、clean --dry-run の対象・状態を比較し、直接統合、cherry-pick、squash、active、stale、unknown の誤分類がないことを確認する。
3. B 削除。通常の remove が submodule 理由で拒否された場合は非ゼロで停止し、手動削除案内の前に親と submodule の未保存変更・未退避コミットを確認する警告と、対象を特定した `ww remove --repo ai-arena --keep-branch --force feat/scoped-rust-lint` 相当の例を示す。単独 repo は --repo を省き、引数を安全に引用する。自動 force・再帰削除は禁止。既に force が拒否された場合は同じ再試行を促さない。clean の継続・エラー形式、既存の手動復旧警告を維持する。
   - 一時 repo の初期化済み submodule で通常拒否後の作業内容・ref 保持、明示再試行成功後の作業ツリー登録消失と同一 branch SHA を確認。Git 版による拒否差はスタブで両経路を固定し、実 Git の結果も記録。dirty、特殊文字、通常の Git エラー、clean の後続処理も検証する。
4. A/B 統合後に `make fmt`、`make lint`、`make test-all`、`tools/performance-budget.json` の benchmark_command を標準と WW_PERF_PATCH_HEAVY=1 で実行。既存予算は変更しない。差分・workflow lint を確認し、測定値と復旧結果を実装 PR に添える。
5. **観測記録の削除**。ww 実装 PR のマージ後、親の最新 main から ww create で別の docs ブランチを作り ww cd で入る。#202 の diff と照合し、2026-12-18 の節とその追加に伴う重複注記のみを削除。2026-10-14、2026-12-21、他の観測と記録ルールを保持する。差分を目視し `git diff --check` と `./tools/workflow-lint.sh --mode=pre-push` を通し、実装 PR を参照する親 PR を作成する。親 PR マージまで削除完了扱いにしない。
