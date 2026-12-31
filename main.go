package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

const version = "0.2.1"
const usage = `codex-quota status [--json]
codex-quota check --min-remaining 0..100 [--json]
codex-quota --version
codex-quota --help`

const helpMain = `Codexの5時間枠と週次枠の残量とリセット日時を表示・判定します。

使い方:
  codex-quota status [--json]
  codex-quota check --min-remaining 0..100 [--json]
  codex-quota --version
  codex-quota --help

サブコマンド:
  status  5時間枠と週次枠の残量とリセット日時を表示
  check   両方の枠が指定残量(%)以上かを判定

オプション:
  --min-remaining 0..100  checkで必要な最低残量(%)（5時間枠・週次枠の両方に適用）
  --json                  結果をJSON (schema_version: 1) で標準出力へ出力
  -h, --help              ヘルプを表示
  --version               バージョンを表示

終了コード:
  0   取得成功（checkでは両方の枠が最低残量以上）
  1   checkで少なくとも一方の枠が最低残量未満
  2   取得失敗、情報不足、期限切れ、応答の矛盾などで判定不能
  64  引数の誤り`

const helpStatus = `5時間枠と週次枠の残量とリセット日時を表示します。

使い方:
  codex-quota status [--json]

オプション:
  --json      結果をJSON (schema_version: 1) で標準出力へ出力
  -h, --help  このヘルプを表示

終了コード:
  0   両方の枠を取得成功
  2   取得失敗、情報不足、期限切れ、応答の矛盾などで判定不能
  64  引数の誤り`

const helpCheck = `5時間枠と週次枠の両方が指定した最低残量(%)以上かを判定します。

使い方:
  codex-quota check --min-remaining 0..100 [--json]

オプション:
  --min-remaining 0..100  必要な最低残量(%)（5時間枠・週次枠の両方に適用）
  --json                  結果をJSON (schema_version: 1) で標準出力へ出力
  -h, --help              このヘルプを表示

終了コード:
  0   両方の枠が最低残量以上
  1   少なくとも一方の枠が最低残量未満
  2   取得失敗、情報不足、期限切れ、応答の矛盾などで判定不能
  64  引数の誤り`

var errInvalidArg = errors.New("invalid argument")

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, readLimits)) }

func run(args []string, out, diag io.Writer, fetch func(context.Context) (limits, error)) int {
	if len(args) == 1 {
		switch args[0] {
		case "--version":
			fmt.Fprintln(out, version)
			return 0
		case "-h", "--help":
			fmt.Fprintln(out, helpMain)
			return 0
		}
	}
	if len(args) == 0 || (args[0] != "status" && args[0] != "check") {
		fmt.Fprintln(diag, usage)
		return 64
	}
	check := args[0] == "check"
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	machine := fs.Bool("json", false, "")
	minLeft := 0
	if check {
		minLeft = -1
		fs.Func("min-remaining", "", func(s string) error {
			if s == "" || minLeft != -1 {
				return errInvalidArg
			}
			n := 0
			for _, r := range s {
				if r < '0' || r > '9' {
					return errInvalidArg
				}
				n = n*10 + int(r-'0')
				if n > 100 {
					return errInvalidArg
				}
			}
			minLeft = n
			return nil
		})
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if check {
				fmt.Fprintln(out, helpCheck)
			} else {
				fmt.Fprintln(out, helpStatus)
			}
			return 0
		}
		fmt.Fprintln(diag, usage)
		return 64
	}
	if fs.NArg() != 0 || minLeft < 0 {
		fmt.Fprintln(diag, usage)
		return 64
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := fetch(ctx)
	if err != nil {
		fmt.Fprintln(diag, fetchErrorMessage(ctx, err))
		return 2
	}
	report, code, reason := evaluate(data, time.Now().UTC().Truncate(time.Second), minLeft)
	if *machine {
		if json.NewEncoder(out).Encode(report) != nil {
			return 2
		}
	} else {
		for i, name := range []string{"5時間", "週次"} {
			w := report.Windows[i]
			if w == nil {
				fmt.Fprintf(out, "%s: 不明\n", name)
				continue
			}
			fmt.Fprintf(out, "%s: 残り %d%%  リセット %s\n", name, w.Remaining, w.Reset.Local().Format(time.RFC3339))
		}
		fmt.Fprintln(out, "確認日時:", report.Checked.Local().Format(time.RFC3339))
	}
	if reason != "" {
		fmt.Fprintln(diag, reason)
	}
	return code
}

func fetchErrorMessage(ctx context.Context, err error) string {
	switch {
	case errors.Is(err, errNotFound):
		return "利用枠を取得できません（Codex CLIが見つかりません）。Codex CLIをインストールし、PATHを確認してください。"
	case errors.Is(err, errTimeout), errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return "利用枠を取得できません（応答が15秒でタイムアウトしました）。通信状態とCodex CLIの動作を確認してください。"
	case errors.Is(err, errStart):
		return "利用枠を取得できません（Codex app-serverを起動できません）。Codex CLIのインストール状態を確認してください。"
	case errors.Is(err, errServerError):
		return "利用枠を取得できません（Codex app-serverがエラーを返しました）。ChatGPTのログイン状態と通信状態を確認してください。"
	default:
		return "利用枠を取得できません（Codex app-serverの応答を解釈できません）。Codex CLIのバージョンとログイン状態を確認してください。"
	}
}
