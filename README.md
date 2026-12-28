# codex-quota

Codex の5時間枠と週次枠について、残量と次のリセット日時を表示する非公式の Windows x64 用 CLI です。自動処理の開始前に、両方の枠に十分な残量があるか判定できます。

## Scoop でインストール

Git と [Scoop](https://scoop.sh/) が必要です。利用枠の取得には、ChatGPT でログイン済みの Codex CLI を PATH から起動できるようにしてください。Go は不要です。

```powershell
scoop bucket add codex-quota https://github.com/shouhon/codex-quota
scoop install codex-quota/codex-quota
codex-quota --version
codex-quota status
```

更新は `scoop update` の後に `scoop update codex-quota` を実行します。削除は `scoop uninstall codex-quota`、配布元の登録解除は `scoop bucket rm codex-quota` です。

## 使い方

```powershell
codex-quota status --json
codex-quota check --min-remaining 10
switch ($LASTEXITCODE) {
    0 { '両方とも残り10%以上です' }
    1 { '残り10%未満の枠があります' }
    default { '判定できないため処理を中止します' }
}
```

最低残量は 0〜100 の整数で指定します。10 を指定した場合、残りがちょうど 10% なら続行できます。呼び出し側では終了コードが 0 のときだけ処理を開始してください。

| 終了コード | 意味 |
| --- | --- |
| 0 | 両方を取得でき、check では両方が最低残量以上 |
| 1 | check で少なくとも一方が最低残量未満 |
| 2 | 取得失敗、情報不足、期限切れ、応答の矛盾などで判定不能 |
| 64 | 引数の誤り |

`status` と `check` はどちらも `--json` に対応します。診断は標準エラーへ出力します。応答を解析できない場合や引数エラーでは JSON を出力しません。

- `schema_version` は 1、`status` は `ok`、`low`、`unknown` のいずれかです。
- `windows` は5時間、週次の順で、確認できない枠は `null` です。各枠に時間幅（`duration_minutes`）、使用率（`used_percent`）、残量（`remaining_percent`）、リセット日時（`resets_at`）を含みます。
- 確認日時（`checked_at`）とリセット日時は JSON では UTC、通常表示では端末の現地時刻です。

## 取得方法と制約

[Codex app-server](https://developers.openai.com/codex/app-server/) を標準入出力で起動し、初期化後に `account/rateLimits/read` を1回呼びます。Codex CLI 0.180.0 で確認しました。Windows では PATH 上の codex.exe または npm 版の標準配置にある本体を使います。応答待ちは最大15秒、終了待ちは追加で最大1秒です。

認証ファイルを直接読み書きせず、会話の作成や推論の依頼もしません。Codex CLI による通信は必要です。取得時点の表示には丸めや反映の遅れがあり得ます。並行処理や開始後の消費は制御できません。

## 開発と配布

Go 1.25 以上の標準ライブラリだけを使います。テストは実際のアカウントに接続しません。

```powershell
gofmt -l .
go vet ./...
go test ./...
go build -trimpath -buildvcs=false -ldflags="-s -w" -o dist/codex-quota.exe .
```

版番号は main.go の `version` で管理します。0.x では機能追加と引数・終了コード・JSON の互換性を変える変更でマイナー、修正でパッチを配布前に一度上げます。文書・テストだけの変更では据え置きます。

Windows x64 用の実行ファイルだけを `codex-quota-<版>-windows-amd64.zip` に収録し、`--version`、タグ `v<版>`、bucket/codex-quota.json の版・URL・ZIP の SHA-256 を照合します。公開済みの ZIP は差し替えません。不具合時は自動処理を止め、[Releases](https://github.com/shouhon/codex-quota/releases) に旧版があれば展開して実行ファイルを直接指定します。初版では修正版の公開まで利用を停止します。
