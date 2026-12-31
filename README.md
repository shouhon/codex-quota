# codex-quota

Codexの5時間枠と週次枠について、残量と次のリセット日時を表示する非公式のWindows x64用CLIです。自動処理を始める前に、両方の枠に十分な残量があるかを判定できます。

## Scoopでインストール

Gitと[Scoop](https://scoop.sh/)が必要です。利用枠を取得するには、ChatGPTでログイン済みのCodex CLIをPATHから起動できる状態にしてください。Goは不要です。

```powershell
scoop bucket add codex-quota https://github.com/shouhon/codex-quota
scoop install codex-quota/codex-quota
codex-quota --version
codex-quota status
```

更新するときは `scoop update` のあとに `scoop update codex-quota` を実行します。アンインストールは `scoop uninstall codex-quota`、バケットの登録解除は `scoop bucket rm codex-quota` です。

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

最低残量は0〜100の整数で指定します。10を指定した場合、残りがちょうど10%なら続行できます。呼び出し側では、終了コードが0のときだけ処理を開始してください。

| 終了コード | 意味 |
| --- | --- |
| 0 | 両方の枠を取得でき、checkでは両方とも最低残量以上 |
| 1 | checkで少なくとも一方の枠が最低残量未満 |
| 2 | 取得失敗、情報不足、期限切れ、応答の矛盾などで判定できない |
| 64 | 引数の誤り |

`status` と `check` はどちらも `--json` と `--help` に対応しています。エラーや残量不足のメッセージは標準エラーに出力します。応答を解析できない場合や引数が誤っている場合はJSONを出力しません。

- `schema_version` は1、`status` は `ok`・`low`・`unknown` のいずれかです。
- `windows` は5時間枠、週次枠の順に入り、確認できない枠は `null` になります。各枠には時間幅（`duration_minutes`）、使用率（`used_percent`）、残量（`remaining_percent`）、リセット日時（`resets_at`）が含まれます。
- 確認日時（`checked_at`）とリセット日時は、JSON出力ではUTC、通常表示では端末の現地時刻で出力されます。

## 取得方法と制約

[Codex app-server](https://developers.openai.com/codex/app-server/)を標準入出力経由で起動し、初期化のあとに `account/rateLimits/read` を1回呼び出します。Codex CLI 0.180.0で動作を確認しています。WindowsではPATH上の `codex.exe`、またはnpm・pnpmなどでインストールしたCodex CLI配下の本体を使います。応答待ちは最大15秒、終了待ちは追加で最大1秒です。

認証ファイルを直接読み書きすることはなく、会話の作成や推論の実行も行いません。ただし、Codex CLIによる通信は必要です。表示される数値には丸めや反映の遅れが生じる場合があります。また、並行処理や処理開始後の利用枠消費までは制御できません。

## 開発と配布

Go 1.25以上の標準ライブラリだけを使っています。テストは実際のアカウントに接続しません。

```powershell
gofmt -l .
go vet ./...
go test ./...
go build -trimpath -buildvcs=false -ldflags="-s -w" -o dist/codex-quota.exe .
```

バージョン番号は `main.go` の `version` で管理します。0.xの間は、機能の追加や引数・終了コード・JSON出力の互換性を変える変更ではマイナーバージョンを、不具合修正ではパッチバージョンを、配布前に1度上げます。文書やテストだけの変更では据え置きます。

配布時はWindows x64用の実行ファイルだけを `codex-quota-<バージョン>-windows-amd64.zip` にまとめ、`--version` の出力、Gitタグ `v<バージョン>`、`bucket/codex-quota.json` の `version`・URL・ZIPのSHA-256が一致することを確認します。公開済みのZIPは差し替えません。不具合が起きた場合は自動処理を止め、[Releases](https://github.com/shouhon/codex-quota/releases)に以前のバージョンがあれば展開して実行ファイルを直接指定してください。初期バージョン（`0.1.0`）には以前のバージョンがないため、修正バージョンが公開されるまで利用を停止します。
