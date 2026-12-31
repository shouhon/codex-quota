package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	errNotFound        = errors.New("Codex CLIが見つかりません")
	errStart           = errors.New("Codex app-serverを起動できません")
	errTimeout         = errors.New("Codex app-serverの応答がタイムアウトしました")
	errServerError     = errors.New("Codex app-serverがエラーを返しました")
	errInvalidResponse = errors.New("Codex app-serverの応答を解釈できません")
)

// npm・pnpm等の起動スクリプトを経由せず、終了を管理できる本体を直接起動する。
func executable() (string, error) {
	return resolveExecutable(runtime.GOOS, exec.LookPath, os.ReadFile, resolveEntrypoint)
}

// Windows ではリンクが重なると、実在する codex.js でも EvalSymlinks が失敗する。
// 空文字列と nil は、実在だけを確認できたため NODE_PATH に限定することを表す。
func resolveEntrypoint(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		if info, statErr := os.Stat(path); statErr == nil && info.Mode().IsRegular() {
			return "", nil
		}
	}
	return resolved, err
}

func resolveExecutable(
	goos string,
	lookPath func(string) (string, error),
	readFile func(string) ([]byte, error),
	resolveJS func(string) (string, error),
) (string, error) {
	path, err := lookPath("codex")
	if err != nil {
		return "", errNotFound
	}
	if goos != "windows" || strings.EqualFold(filepath.Ext(path), ".exe") {
		return path, nil
	}
	// 読み取れない場合も、従来の npm の配置を確認する。
	launch := launcher{nodePath: "node_modules"}
	if readFile != nil {
		if raw, err := readFile(path); err == nil {
			launch = parseLauncher(string(raw))
		}
	}
	if p, ok := launch.findCodex(filepath.Dir(path), lookPath, resolveJS); ok {
		return p, nil
	}
	p, err := lookPath("codex.exe")
	if err != nil {
		return "", errNotFound
	}
	return p, nil
}

func (l launcher) findCodex(dir string, lookPath, resolveJS func(string) (string, error)) (string, bool) {
	if l.js != "" {
		// Node はリンク先の codex.js を基準に依存パッケージを探す。
		js := expandScriptPath(l.js, dir)
		if js == "" || resolveJS == nil {
			return "", false
		}
		resolved, err := resolveJS(js)
		if err != nil {
			return "", false
		}
		if resolved != "" {
			if p, ok := findCodexFromEntrypoint(resolved, lookPath); ok {
				return p, true
			}
		}
	}
	for part := range strings.SplitSeq(l.nodePath, ";") {
		if nm := expandScriptPath(strings.TrimSpace(part), dir); nm != "" {
			if p, ok := findCodexInNodeModules(nm, lookPath); ok {
				return p, true
			}
		}
	}
	return "", false
}

func findCodexInNodeModules(nmDir string, lookPath func(string) (string, error)) (string, bool) {
	nested := filepath.Join(nmDir, "@openai", "codex", "node_modules")
	if p, ok := findPlatformCodex(nested, lookPath); ok {
		return p, true
	}
	return findPlatformCodex(nmDir, lookPath)
}

func findPlatformCodex(nmDir string, lookPath func(string) (string, error)) (string, bool) {
	return findCodexInVendorBase(filepath.Join(nmDir, "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc"), lookPath)
}

func findCodexInVendorBase(base string, lookPath func(string) (string, error)) (string, bool) {
	for _, sub := range []string{"bin", "codex"} {
		if p, err := lookPath(filepath.Join(base, sub, "codex.exe")); err == nil {
			return p, true
		}
	}
	return "", false
}

func findCodexFromEntrypoint(jsPath string, lookPath func(string) (string, error)) (string, bool) {
	pkgRoot := filepath.Dir(filepath.Dir(jsPath))
	if p, ok := findPlatformCodex(filepath.Join(pkgRoot, "node_modules"), lookPath); ok {
		return p, true
	}
	// @openai/codex と同じ node_modules への配置も許容し、無関係な上位は探さない。
	nm := filepath.Dir(filepath.Dir(pkgRoot))
	if strings.EqualFold(filepath.Base(nm), "node_modules") {
		if p, ok := findPlatformCodex(nm, lookPath); ok {
			return p, true
		}
	}
	return findCodexInVendorBase(filepath.Join(pkgRoot, "vendor", "x86_64-pc-windows-msvc"), lookPath)
}

type launcher struct {
	nodePath string
	js       string
}

// pnpm の IF は両方の分岐に共通する設定・起動先だけを使い、条件式は評価しない。
func parseLauncher(script string) launcher {
	var result, left, right launcher
	current := &result
	depth := 0
	for line := range strings.SplitSeq(script, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "@")
		switch {
		case strings.EqualFold(line, ") ELSE ("):
			if depth == 1 {
				current = &right
			}
		case strings.HasSuffix(line, "(") && strings.HasPrefix(strings.ToLower(line), "if "):
			depth++
			if depth == 1 {
				left, right = launcher{}, launcher{}
				current = &left
			}
		case line == ")" && depth > 0:
			depth--
			if depth == 0 {
				current = &result
				if left.nodePath != "" && strings.EqualFold(left.nodePath, right.nodePath) {
					result.nodePath = left.nodePath
				}
				if left.js != "" && strings.EqualFold(left.js, right.js) {
					result.js = left.js
				}
			}
		case depth <= 1:
			current.readLine(line)
		}
		if result.js != "" {
			break
		}
	}
	return result
}

func (l *launcher) readLine(line string) {
	// npm は endLocal に続く最後のコマンドで Node を呼び出す。
	if strings.HasPrefix(strings.ToLower(line), "endlocal & ") {
		line = line[strings.LastIndex(line, "&")+1:]
	}
	// PowerShell の起動行では & に続いて Node とスクリプトを指定する。
	line = strings.TrimPrefix(line, "& ")
	args := splitScriptTokens(line)
	if len(args) < 2 {
		return
	}
	switch strings.ToLower(args[0]) {
	case "set":
		if name, value, ok := strings.Cut(args[1], "="); ok && strings.EqualFold(name, "NODE_PATH") {
			l.nodePath = strings.TrimSuffix(value, ";%NODE_PATH%")
		}
	case "node", "node.exe", "node$exe", "$basedir/node$exe", `%~dp0\node.exe`, `%dp0%\node.exe`, "%_prog%":
		if strings.EqualFold(filepath.Base(args[1]), "codex.js") {
			l.js = args[1]
		}
	}
}

func splitScriptTokens(line string) []string {
	var tokens []string
	var buf strings.Builder
	var quote byte
	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				flush()
			} else {
				buf.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case '"', '\'':
			flush()
			quote = ch
		case ' ', '\t', '\r':
			flush()
		default:
			buf.WriteByte(ch)
		}
	}
	flush()
	return tokens
}

// dev$tools や 100% のような名前と、未展開の変数を区別する。
var scriptVariable = regexp.MustCompile(`(?i)%[^%\\/]+%|%~[a-z]*[0-9]|\$\{[^}]+\}|\$env:|(?:^|[\\/])\$[a-z_]`)

func expandScriptPath(raw, scriptDir string) string {
	if raw == "" {
		return ""
	}
	for _, prefix := range []string{"%~dp0", "%dp0%", "$basedir"} {
		if len(raw) > len(prefix) && strings.EqualFold(raw[:len(prefix)], prefix) {
			if prefix == "$basedir" && raw[len(prefix)] != '/' && raw[len(prefix)] != '\\' {
				return ""
			}
			raw = strings.TrimLeft(raw[len(prefix):], `\/`)
			break
		}
	}
	if scriptVariable.MatchString(raw) {
		return ""
	}
	if !filepath.IsAbs(raw) {
		return filepath.Join(scriptDir, raw)
	}
	return filepath.Clean(raw)
}

func readLimits(ctx context.Context) (limits, error) {
	path, err := executable()
	if err != nil {
		return limits{}, err
	}
	data, err := query(exec.CommandContext(ctx, path, "app-server"))
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return limits{}, errTimeout
	}
	return data, err
}

func query(cmd *exec.Cmd) (limits, error) {
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = time.Second
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return limits{}, errStart
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		_ = in.Close()
		return limits{}, errStart
	}
	if err = cmd.Start(); err != nil {
		_ = in.Close()
		return limits{}, errStart
	}
	data, err := exchange(out, in)
	_ = in.Close()
	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-waitDone:
	case <-timer.C:
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	}
	return data, err
}

func exchange(reader io.Reader, writer io.Writer) (limits, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, 4<<20)
	var data limits
	init := `{"method":"initialize","id":1,"params":{"clientInfo":{"name":"codex-quota","title":"Codex Quota","version":"` + version + `"}}}`
	if _, err := io.WriteString(writer, init+"\n"); err != nil {
		return data, err
	}
	var info map[string]any
	if err := response(scanner, 1, &info); err != nil {
		return data, err
	}
	_, err := io.WriteString(writer, `{"method":"initialized","params":{}}
{"method":"account/rateLimits/read","id":2}
`)
	if err != nil {
		return data, err
	}
	err = response(scanner, 2, &data)
	return data, err
}

func response(s *bufio.Scanner, id int, target any) error {
	for s.Scan() {
		line := bytes.TrimSpace(s.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg struct {
			ID     json.RawMessage
			Method string
			Error  json.RawMessage
			Result json.RawMessage
		}
		if json.Unmarshal(line, &msg) != nil {
			return errInvalidResponse
		}
		if msg.Method != "" {
			continue
		}
		var got int
		if json.Unmarshal(msg.ID, &got) != nil || got != id {
			continue
		}
		errBytes := bytes.TrimSpace(msg.Error)
		if len(errBytes) > 0 && !bytes.Equal(errBytes, []byte("null")) {
			return errServerError
		}
		resBytes := bytes.TrimSpace(msg.Result)
		if len(resBytes) == 0 || resBytes[0] != '{' || json.Unmarshal(resBytes, target) != nil {
			return errInvalidResponse
		}
		return nil
	}
	return errInvalidResponse
}
