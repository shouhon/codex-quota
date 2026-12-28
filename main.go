package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"
)

const version = "0.1.0"
const usage = `codex-quota status [--json]
codex-quota check --min-remaining 0..100 [--json]
codex-quota --version`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, readLimits)) }

func run(args []string, out, diag io.Writer, fetch func(context.Context) (limits, error)) int {
	if len(args) == 1 {
		switch args[0] {
		case "--version":
			fmt.Fprintln(out, version)
			return 0
		case "-h", "--help":
			fmt.Fprintln(out, usage)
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
				return flag.ErrHelp
			}
			n := 0
			for _, r := range s {
				if r < '0' || r > '9' {
					return flag.ErrHelp
				}
				n = n*10 + int(r-'0')
				if n > 100 {
					return flag.ErrHelp
				}
			}
			minLeft = n
			return nil
		})
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || minLeft < 0 {
		fmt.Fprintln(diag, usage)
		return 64
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	data, err := fetch(ctx)
	if err != nil {
		fmt.Fprintln(diag, "利用枠を取得できません。Codex CLI のインストール、ChatGPT ログイン、通信状態を確認してください。")
		return 2
	}
	report, code := evaluate(data, time.Now().UTC().Truncate(time.Second), minLeft)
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
	if code == 2 {
		fmt.Fprintln(diag, "利用枠の情報が不足しているか、値が無効です。")
	}
	if code == 1 {
		fmt.Fprintln(diag, "残量が指定値を下回っています。")
	}
	return code
}
