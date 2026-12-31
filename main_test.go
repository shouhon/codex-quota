package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample = `{"limitId":"codex","secondary":{"usedPercent":90,"windowDurationMins":300,"resetsAt":4102444800},"primary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":4102444800}}`

func parseSample(t *testing.T, raw string) limits {
	t.Helper()
	var d limits
	if err := json.Unmarshal([]byte(raw), &d.Single); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestCheck(t *testing.T) {
	for _, test := range []struct {
		from, to string
		code     int
	}{
		{"90", "91", 1}, {"90", "90", 0}, {"90", "89", 0}, {"20", "99", 1}, {"90", "null", 2}, {"90", "101", 2}, {"90", "-1", 2}, {"300", "301", 2}, {"300", "10080", 2}, {"4102444800", "1", 2}, {"codex", "other", 2}, {`"primary"`, `"rateLimitReachedType":"blocked","primary"`, 2},
	} {
		d := parseSample(t, strings.Replace(sample, test.from, test.to, 1))
		var out, diag bytes.Buffer
		code := run([]string{"check", "--json", "--min-remaining", "10"}, &out, &diag, func(context.Context) (limits, error) { return d, nil })
		var r result
		if code != test.code || json.Unmarshal(out.Bytes(), &r) != nil || r.Schema != 1 || (code == 0 && (r.Windows[0].Remaining < 10 || r.Windows[1].Minutes != 10080)) {
			t.Errorf("%+v: %d %s", test, code, out.String())
		}
	}
}

func TestArguments(t *testing.T) {
	cases := []string{
		"",
		"unknown",
		"check",
		"check --min-remaining -1",
		"check --min-remaining 101",
		"check --min-remaining 10 --min-remaining 20",
		"check --min-remaining=",
		"status --min-remaining 10",
		"status --unknown",
		"check --min-remaining 1.5",
		"status extra",
	}
	for _, args := range cases {
		var out, diag bytes.Buffer
		code := run(strings.Fields(args), &out, &diag, nil)
		if code != 64 {
			t.Fatalf("%q: got code %d, want 64", args, code)
		}
		if out.Len() != 0 {
			t.Fatalf("%q: unexpected stdout %q", args, out.String())
		}
		if !strings.Contains(diag.String(), "codex-quota status") {
			t.Fatalf("%q: missing usage in stderr %q", args, diag.String())
		}
	}
}

func TestHelpAndVersion(t *testing.T) {
	var out, diag bytes.Buffer
	if code := run([]string{"--version"}, &out, &diag, nil); code != 0 || strings.TrimSpace(out.String()) != version || diag.Len() != 0 {
		t.Fatalf("--version: code=%d out=%q diag=%q", code, out.String(), diag.String())
	}

	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"-h"}, []string{"使い方:", "終了コード:", "0", "1", "2", "64"}},
		{[]string{"--help"}, []string{"使い方:", "終了コード:", "0", "1", "2", "64"}},
		{[]string{"status", "-h"}, []string{"codex-quota status", "終了コード:", "0", "2", "64"}},
		{[]string{"status", "--help"}, []string{"codex-quota status", "終了コード:", "0", "2", "64"}},
		{[]string{"check", "-h"}, []string{"codex-quota check", "--min-remaining", "終了コード:", "0", "1", "2", "64"}},
		{[]string{"check", "--help"}, []string{"codex-quota check", "--min-remaining", "終了コード:", "0", "1", "2", "64"}},
	} {
		out.Reset()
		diag.Reset()
		code := run(tc.args, &out, &diag, nil)
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("%v: code=%d diag=%q", tc.args, code, diag.String())
		}
		for _, w := range tc.want {
			if !strings.Contains(out.String(), w) {
				t.Fatalf("%v: missing %q in %q", tc.args, w, out.String())
			}
		}
	}
}

func TestStatus(t *testing.T) {
	d := parseSample(t, sample)
	var out, diag bytes.Buffer
	code := run([]string{"status"}, &out, &diag, func(context.Context) (limits, error) { return d, nil })
	if code != 0 || diag.Len() != 0 {
		t.Fatalf("status: code=%d diag=%q", code, diag.String())
	}
	for _, want := range []string{"5時間: 残り 10%", "週次: 残り 80%", "確認日時:"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("status stdout missing %q: %q", want, out.String())
		}
	}

	// 残量0%でもstatusは取得成功(0)
	zero := parseSample(t, strings.Replace(sample, "90", "100", 1))
	out.Reset()
	diag.Reset()
	if code := run([]string{"status"}, &out, &diag, func(context.Context) (limits, error) { return zero, nil }); code != 0 || diag.Len() != 0 {
		t.Fatalf("status zero: code=%d diag=%q", code, diag.String())
	}

	// 片枠欠損時は「不明」を表示し終了コード2
	missing5h := parseSample(t, `{"limitId":"codex","primary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":4102444800}}`)
	out.Reset()
	diag.Reset()
	if code := run([]string{"status"}, &out, &diag, func(context.Context) (limits, error) { return missing5h, nil }); code != 2 {
		t.Fatalf("status missing5h: code=%d", code)
	}
	if !strings.Contains(out.String(), "5時間: 不明") || !strings.Contains(out.String(), "週次: 残り 80%") {
		t.Fatalf("status missing5h stdout: %q", out.String())
	}
	if !strings.Contains(diag.String(), "5時間枠の情報がありません") {
		t.Fatalf("status missing5h diag: %q", diag.String())
	}

	// status --json
	out.Reset()
	diag.Reset()
	if code := run([]string{"status", "--json"}, &out, &diag, func(context.Context) (limits, error) { return d, nil }); code != 0 || diag.Len() != 0 {
		t.Fatalf("status --json: code=%d diag=%q", code, diag.String())
	}
	var r result
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Status != "ok" || r.Windows[0].Remaining != 10 || r.Windows[1].Remaining != 80 {
		t.Fatalf("status --json output: err=%v r=%+v", err, r)
	}

	// 取得エラー時は --json でもJSONを出力しない
	out.Reset()
	diag.Reset()
	if code := run([]string{"status", "--json"}, &out, &diag, func(context.Context) (limits, error) { return limits{}, errNotFound }); code != 2 || out.Len() != 0 {
		t.Fatalf("fetch error with --json: code=%d out=%q", code, out.String())
	}
}

func TestDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errNotFound, "Codex CLIが見つかりません"},
		{errTimeout, "タイムアウト"},
		{context.DeadlineExceeded, "タイムアウト"},
		{errStart, "起動できません"},
		{errServerError, "エラーを返しました"},
		{errInvalidResponse, "応答を解釈できません"},
		{errors.New("private secret detail"), "応答を解釈できません"},
	} {
		var out, diag bytes.Buffer
		code := run([]string{"status"}, &out, &diag, func(context.Context) (limits, error) { return limits{}, tc.err })
		if code != 2 || out.Len() != 0 {
			t.Fatalf("%v: code=%d out=%q", tc.err, code, out.String())
		}
		if !strings.Contains(diag.String(), tc.want) || strings.Contains(diag.String(), "private") {
			t.Fatalf("%v: diag=%q, want %q without private", tc.err, diag.String(), tc.want)
		}
	}

	// 残量不足時は対象枠と残量・指定値を出力
	d := parseSample(t, strings.Replace(strings.Replace(sample, "90", "92", 1), "20", "95", 1))
	var out, diag bytes.Buffer
	code := run([]string{"check", "--json", "--min-remaining", "10"}, &out, &diag, func(context.Context) (limits, error) { return d, nil })
	if code != 1 {
		t.Fatalf("low code=%d", code)
	}
	for _, want := range []string{"指定値(10%)", "5時間枠: 残り8%", "週次枠: 残り5%"} {
		if !strings.Contains(diag.String(), want) {
			t.Fatalf("low diag=%q, want %q", diag.String(), want)
		}
	}
}

func TestEvaluateEdges(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()

	// ByIDにcodexキー無し
	if _, code, reason := evaluate(limits{ByID: map[string]snapshot{"other": {}}}, now, 0); code != 2 || !strings.Contains(reason, "codex") {
		t.Fatalf("missing codex key: code=%d reason=%q", code, reason)
	}

	// ByIDがnilかつSingle.IDがnil
	if _, code, reason := evaluate(limits{}, now, 0); code != 2 || !strings.Contains(reason, "limitId") {
		t.Fatalf("missing limitId: code=%d reason=%q", code, reason)
	}

	// resetsAt == now.Unix() は期限切れ扱い
	atNow := parseSample(t, strings.Replace(sample, "4102444800", fmt.Sprintf("%d", now.Unix()), 1))
	if _, code, reason := evaluate(atNow, now, 0); code != 2 || !strings.Contains(reason, "リセット日時") {
		t.Fatalf("resetsAt == now: code=%d reason=%q", code, reason)
	}

	// resetsAt の上限値(253402300799)と超過
	atMax := parseSample(t, strings.Replace(sample, "4102444800", "253402300799", 1))
	if _, code, _ := evaluate(atMax, now, 0); code != 0 {
		t.Fatalf("resetsAt max: code=%d", code)
	}
	overMax := parseSample(t, strings.Replace(sample, "4102444800", "253402300800", 1))
	if _, code, reason := evaluate(overMax, now, 0); code != 2 || !strings.Contains(reason, "リセット日時") {
		t.Fatalf("resetsAt over max: code=%d reason=%q", code, reason)
	}

	// rateLimitReachedTypeが空文字列なら矛盾扱いにならない
	emptyReached := parseSample(t, strings.Replace(sample, `"primary"`, `"rateLimitReachedType":"","primary"`, 1))
	if _, code, reason := evaluate(emptyReached, now, 10); code != 0 || reason != "" {
		t.Fatalf("empty reached: code=%d reason=%q", code, reason)
	}

	// rateLimitReachedTypeあり＋5時間枠が残り0%は矛盾ではない
	reachedZero := parseSample(t, strings.Replace(strings.Replace(sample, "90", "100", 1), `"primary"`, `"rateLimitReachedType":"blocked","primary"`, 1))
	if _, code, _ := evaluate(reachedZero, now, 0); code != 0 {
		t.Fatalf("reached zero status: code=%d", code)
	}
	if _, code, reason := evaluate(reachedZero, now, 10); code != 1 || !strings.Contains(reason, "5時間枠: 残り0%") {
		t.Fatalf("reached zero check: code=%d reason=%q", code, reason)
	}
}

func TestResolveExecutable(t *testing.T) {
	makeLook := func(table map[string]string) func(string) (string, error) {
		return func(name string) (string, error) {
			if v, ok := table[name]; ok {
				return v, nil
			}
			return "", exec.ErrNotFound
		}
	}
	noRead := func(string) ([]byte, error) { return nil, os.ErrNotExist }
	noLink := func(p string) (string, error) { return p, nil }

	// 非Windowsはcodexをそのまま返す
	got, err := resolveExecutable("linux", makeLook(map[string]string{"codex": "/usr/local/bin/codex"}), noRead, noLink)
	if err != nil || got != "/usr/local/bin/codex" {
		t.Fatalf("linux: got=%q err=%v", got, err)
	}

	// Windowsで大文字.EXEはそのまま返す
	got, err = resolveExecutable("windows", makeLook(map[string]string{"codex": `C:\tools\CODEX.EXE`}), noRead, noLink)
	if err != nil || got != `C:\tools\CODEX.EXE` {
		t.Fatalf("windows .EXE: got=%q err=%v", got, err)
	}

	// npmネスト配置
	npmDir := filepath.Join("C:", "npm")
	cmdPath := filepath.Join(npmDir, "codex.cmd")
	nestedBin := filepath.Join(npmDir, "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	got, err = resolveExecutable("windows", makeLook(map[string]string{"codex": cmdPath, nestedBin: nestedBin}), noRead, noLink)
	if err != nil || got != nestedBin {
		t.Fatalf("nested npm: got=%q err=%v", got, err)
	}

	// npmフラット(hoisted)配置
	hoistedCodex := filepath.Join(npmDir, "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "codex", "codex.exe")
	got, err = resolveExecutable("windows", makeLook(map[string]string{"codex": cmdPath, hoistedCodex: hoistedCodex}), noRead, noLink)
	if err != nil || got != hoistedCodex {
		t.Fatalf("hoisted npm: got=%q err=%v", got, err)
	}

	// pnpm配置（NODE_PATHから解決）
	pnpmBinDir := filepath.Join(`C:\`, "scoop", "apps", "pnpm", "current", "bin")
	pnpmCmd := filepath.Join(pnpmBinDir, "codex.cmd")
	pnpmStoreNM := filepath.Join(`C:\`, "scoop", "persist", "pnpm", "store", "v11", "links", "@openai", "codex", "0.180.0", "hash", "node_modules")
	pnpmExe := filepath.Join(pnpmStoreNM, "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	pnpmScript := fmt.Sprintf("@SETLOCAL\r\n@SET \"NODE_PATH=%s;%s;%%NODE_PATH%%\"\r\nnode \"%%~dp0\\..\\global\\v11\\g\\node_modules\\@openai\\codex\\bin\\codex.js\" %%*\r\n",
		filepath.Join(pnpmStoreNM, "@openai", "codex", "node_modules"), pnpmStoreNM)
	got, err = resolveExecutable(
		"windows",
		makeLook(map[string]string{"codex": pnpmCmd, pnpmExe: pnpmExe}),
		func(p string) ([]byte, error) {
			if p == pnpmCmd {
				return []byte(pnpmScript), nil
			}
			return nil, os.ErrNotExist
		},
		noLink,
	)
	if err != nil || got != pnpmExe {
		t.Fatalf("pnpm NODE_PATH: got=%q err=%v", got, err)
	}

	// pnpm等の起動スクリプト（codex.jsのシンボリックリンク解決経由）
	globalJS := filepath.Clean(filepath.Join(pnpmBinDir, "..", "global", "v11", "g", "node_modules", "@openai", "codex", "bin", "codex.js"))
	storeJS := filepath.Join(pnpmStoreNM, "@openai", "codex", "bin", "codex.js")
	scriptNoNodePath := "@SETLOCAL\r\nnode \"%~dp0\\..\\global\\v11\\g\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n"
	got, err = resolveExecutable(
		"windows",
		makeLook(map[string]string{"codex": pnpmCmd, pnpmExe: pnpmExe}),
		func(p string) ([]byte, error) {
			if p == pnpmCmd {
				return []byte(scriptNoNodePath), nil
			}
			return nil, os.ErrNotExist
		},
		func(p string) (string, error) {
			if p == globalJS {
				return storeJS, nil
			}
			return p, nil
		},
	)
	if err != nil || got != pnpmExe {
		t.Fatalf("pnpm symlink codex.js: got=%q err=%v", got, err)
	}

	// リンク元・実体の上位や起動スクリプトの隣に別バージョンが残っていても選ばない。
	platformExe := func(nm string) string {
		return filepath.Join(nm, "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc", "bin", "codex.exe")
	}
	oldNM := filepath.Join(pnpmBinDir, "..", "node_modules")
	oldExe := platformExe(oldNM)
	localExe := platformExe(filepath.Join(pnpmBinDir, "node_modules"))
	upperExe := platformExe(filepath.Join(pnpmStoreNM, "..", "..", "node_modules"))
	oldJS := filepath.Join(oldNM, "@openai", "codex", "bin", "codex.js")
	links := map[string]string{globalJS: storeJS, oldJS: oldJS}
	resolve := func(cmd, script string, exes ...string) (string, error) {
		table := map[string]string{"codex": cmd}
		for _, exe := range exes {
			table[exe] = exe
		}
		return resolveExecutable("windows", makeLook(table), func(p string) ([]byte, error) {
			if p == cmd {
				return []byte(script), nil
			}
			return nil, os.ErrNotExist
		}, func(p string) (string, error) {
			if target, ok := links[p]; ok {
				return target, nil
			}
			return "", os.ErrNotExist
		})
	}
	oldNode := `node "` + oldJS + `" %*`
	oldSet := `@SET "NODE_PATH=` + oldNM + `"`
	missing := `node "` + filepath.Join(oldNM, "@openai", "codex", "missing", "codex.js") + `" %*`
	npmJS := filepath.Join(pnpmBinDir, "node_modules", "@openai", "codex", "bin", "codex.js")
	links[npmJS] = npmJS
	// Windows でファイルは存在するが、リンク先の絶対パスを取得できない場合。
	unresolvedJS := filepath.Join(oldNM, "@openai", "codex", "bin", "linked", "codex.js")
	links[unresolvedJS] = ""
	links[filepath.Join(pnpmBinDir, "X", "bin", "codex.js")] = oldJS
	npmLaunch := `endLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & set PATHEXT=%PATHEXT:;.JS;=;% & "%_prog%"  "%dp0%\node_modules\@openai\codex\bin\codex.js" %*`

	// pnpm の両分岐が同じ場所を指す場合は、環境変数や node.exe の有無に依存しない。
	pnpmBlock := `@IF NOT DEFINED NODE_PATH (
  @SET "NODE_PATH=` + pnpmStoreNM + `"
) ELSE (
  @SET "NODE_PATH=` + pnpmStoreNM + `;%NODE_PATH%"
)
@IF EXIST "%~dp0\node.exe" (
  "%~dp0\node.exe"  "` + oldJS + `" %*
) ELSE (
  @SET PATHEXT=%PATHEXT:;.JS;=;%
  node  "` + oldJS + `" %*
)`
	for _, tc := range []struct {
		name   string
		script string
		exes   []string
		want   string
	}{
		{"pnpm branch entrypoint", pnpmBlock, []string{oldExe, pnpmExe}, oldExe},
		{"pnpm branch NODE_PATH", pnpmBlock, []string{pnpmExe}, pnpmExe},
		{"link parent", scriptNoNodePath, []string{oldExe, pnpmExe}, pnpmExe},
		{"shim neighbor", scriptNoNodePath, []string{localExe, pnpmExe}, pnpmExe},
		{"stale NODE_PATH", oldSet + "\n" + scriptNoNodePath, []string{oldExe, pnpmExe}, pnpmExe},
		{"unrelated parent", scriptNoNodePath, []string{oldExe, upperExe}, ""},
		{"comments", "rem " + oldSet + "\n:: " + oldNode + "\n# " + oldNode, []string{oldExe}, ""},
		{"echo", "echo " + oldSet + "\necho " + oldNode, []string{oldExe}, ""},
		{"not a command", `set "BACKUP_NODE_PATH=` + oldNM + `"` + "\nnode other.js " + oldJS, []string{oldExe}, ""},
		{"different branches", "if 1==2 (\n" + oldNode + "\n) else (\n" + missing + "\n)", []string{oldExe}, ""},
		{"inactive inline", "if 1==2 " + oldNode, []string{oldExe}, ""},
		{"inactive block", "@IF 1==2 (\r\n  " + oldSet + "\r\n  " + oldNode + "\r\n)", []string{oldExe}, ""},
		{"existing junction with NODE_PATH", `@SET "NODE_PATH=` + pnpmStoreNM + `"` + "\n" + `node "` + unresolvedJS + `" %*`, []string{pnpmExe, oldExe}, pnpmExe},
		{"missing entrypoint", missing, []string{oldExe}, ""},
		{"missing with stale settings", oldSet + "\n" + missing, []string{oldExe, localExe}, ""},
		{"npm launch", npmLaunch, []string{localExe}, localExe},
		{"pnpm PowerShell", `& "node$exe" "$basedir/../global/v11/g/node_modules/@openai/codex/bin/codex.js" $args`, []string{pnpmExe}, pnpmExe},
		{"unknown variable prefix", `node "$basedirX/bin/codex.js"`, []string{oldExe}, ""},
		{"npm commented out", "rem " + npmLaunch, []string{localExe}, ""},
		{"ignore inactive before valid", "rem " + oldNode + "\n" + scriptNoNodePath, []string{oldExe, pnpmExe}, pnpmExe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolve(pnpmCmd, tc.script, tc.exes...)
			var wantErr error
			if tc.want == "" {
				wantErr = errNotFound
			}
			if got != tc.want || !errors.Is(err, wantErr) {
				t.Fatalf("got=%q err=%v want=%q", got, err, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		dir   string
		valid bool
	}{
		{"dev$tools", true},
		{"100% ready", true},
		{"%UNKNOWN%", false},
		{"$UNKNOWN", false},
		{"${UNKNOWN}", false},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			nm := filepath.Join(pnpmBinDir, tc.dir, "node_modules")
			exe := platformExe(nm)
			got, err := resolve(pnpmCmd, `@SET "NODE_PATH=`+nm+`"`, exe)
			if tc.valid {
				if err != nil || got != exe {
					t.Fatalf("got=%q err=%v want=%q", got, err, exe)
				}
			} else if !errors.Is(err, errNotFound) || got != "" {
				t.Fatalf("got=%q err=%v", got, err)
			}
		})
	}

	// 展開したスクリプトのディレクトリ名は再解釈しない。
	specialDir := filepath.Join(pnpmBinDir, "dev$tools", "100%")
	specialJS := filepath.Join(specialDir, "bin", "codex.js")
	links[specialJS] = storeJS
	got, err = resolve(filepath.Join(specialDir, "codex.cmd"), `node "%~dp0\bin\codex.js" %*`, pnpmExe)
	if err != nil || got != pnpmExe {
		t.Fatalf("literal script dir: got=%q err=%v", got, err)
	}

	// codex.exe フォールバック
	got, err = resolveExecutable("windows", makeLook(map[string]string{"codex": cmdPath, "codex.exe": `C:\bin\codex.exe`}), noRead, noLink)
	if err != nil || got != `C:\bin\codex.exe` {
		t.Fatalf("fallback codex.exe: got=%q err=%v", got, err)
	}

	// 未検出
	if _, err := resolveExecutable("windows", makeLook(map[string]string{}), noRead, noLink); !errors.Is(err, errNotFound) {
		t.Fatalf("not found: err=%v", err)
	}
}

func TestExchange(t *testing.T) {
	var sent bytes.Buffer
	d, err := exchange(strings.NewReader(`
{"id":1,"error":null,"result":{}}
{"method":"notification"}
{"id":9,"error":{}}
{"id":2,"error":null,"result":{"rateLimits":{"limitId":"other"},"rateLimitsByLimitId":{"other":{},"codex":`+sample+`}}}
`), &sent)
	if err != nil {
		t.Fatal(err)
	}
	if _, code, _ := evaluate(d, time.Now(), 10); code != 0 {
		t.Fatal(code)
	}
	lines := strings.Split(strings.TrimSpace(sent.String()), "\n")
	if len(lines) != 3 {
		t.Fatal(sent.String())
	}
	for i, method := range []string{"initialize", "initialized", "account/rateLimits/read"} {
		var m struct {
			Method string
			ID     int
		}
		if json.Unmarshal([]byte(lines[i]), &m) != nil || m.Method != method || m.ID != []int{1, 0, 2}[i] {
			t.Fatal(lines[i])
		}
	}
	for _, tc := range []struct {
		raw  string
		want error
	}{
		{`{"id":1,"error":{"message":"private"}}`, errServerError},
		{`{"id":1,"result":null}`, errInvalidResponse},
		{"invalid", errInvalidResponse},
	} {
		sent.Reset()
		_, err := exchange(strings.NewReader(tc.raw), &sent)
		if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "private") || strings.Contains(sent.String(), "initialized") {
			t.Fatalf("%q: err=%v sent=%q", tc.raw, err, sent.String())
		}
	}
}

func TestTimeout(t *testing.T) {
	if os.Getenv("QUOTA_TEST_CHILD") == "1" {
		fmt.Fprintln(os.Stderr, "private")
		time.Sleep(5 * time.Second)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestTimeout$")
	cmd.Env = append(os.Environ(), "QUOTA_TEST_CHILD=1")
	start := time.Now()
	if _, err := query(cmd); err == nil || ctx.Err() == nil || cmd.ProcessState == nil || time.Since(start) > 3*time.Second {
		t.Fatal("タイムアウト処理に失敗")
	}
}
