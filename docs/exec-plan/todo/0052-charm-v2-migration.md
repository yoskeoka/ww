# `ww i` の Charm v2 移行
> **Execution**: Use `/execute-task` to implement this plan. After implementation is complete, use `/review-task` to prepare and create the PR.

## 目的と完了条件

`ww i` のプロンプトを提供する Huh と、キーバインドに使う Bubbles をともに `charm.land/*/v2` に移行する。Go のモジュールグラフで Huh、Bubbles、Bubble Tea、Lip Gloss の旧モジュールパスが解消され、Go 1.27 でビルドできることを確認する。公開 CLI の操作、確認手順、終了時の出力は現行仕様を満たすこと。

PR #332 で Bubbles v1.0.1 に更新済み。v2 は別モジュールで、Huh v1 の `KeyMap.Quit` は旧 Bubbles の `key.Binding` を受け取る。Huh v2 に揃えると同じ箇所で Bubbles v2 の型を使える。Bubble Tea v2 と Lip Gloss v2 の解決は Go の依存解決に任せ、実装 PR に最終バージョンを記録する。計画時の安定版候補は Huh v2.0.3 と Bubbles v2.2.2。実装開始時に Go 1.27 と互換性のある v2 安定版を確認して固定する。

## 現行の参照先

| パスと範囲 | 対象 |
| --- | --- |
| `go.mod:3–24` | Go 1.27、Huh と Bubbles の直接依存、Bubble Tea と Lip Gloss の間接依存 |
| `internal/interactive/huh_ui.go:36–226` | `HuhSession.SelectAction`、`HuhListUI` の選択・入力・確認フォーム |
| `internal/interactive/huh_ui.go:228–270` | `runHuhForm` のストリームと終了キー、選択肢の表示行数 |
| `cmd/ww/sub_interactive.go:41–105` | TTY の前提、プロンプトの出力先、`Open` のパス出力 |
| `integration_pty_test.go:15–105` | `TestInteractivePTYQuitSmoke`、`TestInteractivePTYListOpenSmoke`、`startInteractivePTY` |
| `internal/testutil/pty_unix.go:36–78` | `RunWWPTY` の `TERM=dumb` 指定と標準出力の分離 |
| `docs/specs/interactive-mode.md` | 端末・ストリーム、操作フロー、CLI との同等性 |
| `docs/specs/testing.md#pty-backed-interactive-smoke-coverage` | PTY テストで保証する挙動 |
| `docs/design-decisions/adr/0011-interactive-foundation.md` | Huh による段階的なプロンプトの設計 |

上流資料 [Huh v2 移行ガイド](https://github.com/charmbracelet/huh/blob/v2.0.3/UPGRADE_GUIDE_V2.md)、[Bubbles v2 移行ガイド](https://github.com/charmbracelet/bubbles/blob/v2.2.2/UPGRADE_GUIDE_V2.md)、[Bubble Tea v2 移行ガイド](https://github.com/charmbracelet/bubbletea/blob/v2.0.0/UPGRADE_GUIDE_V2.md)

## 変更範囲

| 種別 | パス | 内容 |
| --- | --- | --- |
| (MODIFY) | `docs/specs/testing.md` | 通常の端末モードでの入力・終了と、描画出力の分離を PTY の検証契約に加える |
| (MODIFY) | `go.mod`、`go.sum` | v2 の依存をまとめて更新し、`go mod tidy` で整理する |
| (MODIFY) | `internal/interactive/huh_ui.go` | Huh と Bubbles の import を更新し、フォームの互換性調整をこの層で行う |
| (MODIFY) | `integration_pty_test.go`、`internal/testutil/pty_unix.go` | 既存の `TERM=dumb` のシナリオに加え、通常の端末モードを選べるようにして新しい描画経路を検証する |
| (DELETE) | `docs/exec-plan/todo/0052-charm-v2-migration.md` | 実装の検証と PR 準備を終えた時点で削除する |

`docs/specs/interactive-mode.md` の現行契約を受け入れ条件に使う。spec の更新は PTY の検証契約に行う。端末制御シーケンスや配色は目視確認の対象とし、スナップショットによる固定は行わない。

## 実装手順

1. テスト仕様を先に更新する。現在の `TERM=dumb` での番号入力経路に加え、`TERM=xterm-256color` の PTY 上で選択とフィルター入力を通し、`q` と `Ctrl+C` でそれぞれ終了できることを検証対象にする。正常終了時の stdout は空、`open` では選択した絶対パスと改行のみと定義する。
2. Huh と Bubbles の v2 を同時に導入し、import を切り替えて `go mod tidy` を実行する。通常の端末モードで `WithInput`、`WithOutput`、`WithKeyMap` と `ErrUserAborted` の扱いを確認する。選択肢の表示行数、入力とメニューのキー、確認の既定値に差が出た場合は、現行仕様に沿ってアダプターを調整する。
3. PTY テストで、候補を 2 件以上用意し、文字入力で絞り込んだ候補を選択して `open` の結果を確認する。キー送信は安定したプロンプトの表示を待って行う。通常の端末モードで端末問い合わせが検証の妨げになる場合は、テスト側で必要な応答を扱う。既存の `TERM=dumb` の smoke test も通す。
4. 独立に行える依存グラフ確認と端末確認を済ませてから、実装 PR を準備する。実装 PR に確認したプラットフォーム、端末種別、解決した依存バージョンを残す。

## 検証

- `go list -mod=readonly -m all` で Huh、Bubbles、Bubble Tea、Lip Gloss の v2 を確認し、旧 4 モジュールパスが残っていないことを確認する。再度 `go mod tidy` して依存差分が増えないことを確認する。
- `go test -mod=readonly -count=1 -run '^TestInteractivePTY' -v .` で両方の端末モードを実行する。通常モードの絞り込みは対象パスと完全一致、メニュー選択による終了と終了キーは stdout が厳密に空であることを確認する。
- Linux の端末で一時リポジトリを使って、矢印キーと `j/k`、一覧の `/` フィルター、ブランチ入力から作成プレビュー、削除と clean のキャンセルを確認する。キャンセル時は対象 worktree が残ることを確認する。macOS でも同じ PTY テストとスモーク確認を行える環境があれば実行し、利用できない場合はその範囲を PR に記録する。
- CI で `make lint`、`make test-all`、`make build` を確認する。
