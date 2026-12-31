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
	return resolveExecutable(runtime.GOOS, exec.LookPath, os.ReadFile, filepath.EvalSymlinks)
}

func resolveExecutable(
	goos string,
	lookPath func(string) (string, error),
	readFile func(string) ([]byte, error),
	evalSymlinks func(string) (string, error),
) (string, error) {
	path, err := lookPath("codex")
	if err != nil {
		return "", errNotFound
	}
	if goos != "windows" || strings.EqualFold(filepath.Ext(path), ".exe") {
		return path, nil
	}
	dir := filepath.Dir(path)
	if p, ok := findCodexInNodeModules(filepath.Join(dir, "node_modules"), lookPath); ok {
		return p, nil
	}
	if readFile != nil {
		if raw, err := readFile(path); err == nil {
			script := string(raw)
			for _, nmDir := range scriptNodeModulesDirs(script, dir) {
				if p, ok := findCodexInNodeModules(nmDir, lookPath); ok {
					return p, nil
				}
			}
			for _, jsPath := range scriptCodexJSPaths(script, dir) {
				candidates := []string{jsPath}
				if evalSymlinks != nil {
					if resolved, err := evalSymlinks(jsPath); err == nil && resolved != "" && resolved != jsPath {
						candidates = append(candidates, resolved)
					}
				}
				for _, candidate := range candidates {
					if p, ok := findCodexFromEntrypoint(candidate, lookPath); ok {
						return p, nil
					}
				}
			}
		}
	}
	p, err := lookPath("codex.exe")
	if err != nil {
		return "", errNotFound
	}
	return p, nil
}

func findCodexInNodeModules(nmDir string, lookPath func(string) (string, error)) (string, bool) {
	bases := []string{
		filepath.Join(nmDir, "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc"),
		filepath.Join(nmDir, "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc"),
	}
	for _, base := range bases {
		if p, ok := findCodexInVendorBase(base, lookPath); ok {
			return p, true
		}
	}
	return "", false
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
	if p, ok := findCodexInVendorBase(filepath.Join(pkgRoot, "vendor", "x86_64-pc-windows-msvc"), lookPath); ok {
		return p, true
	}
	for cur := pkgRoot; ; {
		nmDir := filepath.Join(cur, "node_modules")
		if strings.EqualFold(filepath.Base(cur), "node_modules") {
			nmDir = cur
		}
		if p, ok := findCodexInNodeModules(nmDir, lookPath); ok {
			return p, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return "", false
}

func scriptNodeModulesDirs(script, scriptDir string) []string {
	var dirs []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(script, "\n") {
		upper := strings.ToUpper(line)
		idx := strings.Index(upper, "NODE_PATH=")
		if idx < 0 {
			continue
		}
		val := strings.TrimSpace(line[idx+len("NODE_PATH="):])
		val = strings.Trim(val, `"'`)
		for _, part := range strings.Split(val, ";") {
			p := expandScriptPath(strings.Trim(strings.TrimSpace(part), `"'`), scriptDir)
			if p == "" {
				continue
			}
			key := strings.ToLower(p)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			dirs = append(dirs, p)
		}
	}
	return dirs
}

func scriptCodexJSPaths(script, scriptDir string) []string {
	var paths []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(script, "\n") {
		for _, tok := range splitScriptTokens(line) {
			if !strings.HasSuffix(strings.ToLower(tok), "codex.js") {
				continue
			}
			p := expandScriptPath(tok, scriptDir)
			if p == "" {
				continue
			}
			key := strings.ToLower(p)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			paths = append(paths, p)
		}
	}
	return paths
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

func expandScriptPath(raw, scriptDir string) string {
	if raw == "" {
		return ""
	}
	prefix := scriptDir + string(filepath.Separator)
	p := raw
	for _, placeholder := range []string{"%~dp0", "%~DP0", "%dp0%", "%DP0%", "$basedir"} {
		p = strings.ReplaceAll(p, placeholder, prefix)
	}
	if strings.Contains(p, "%") || strings.Contains(p, "$") {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(scriptDir, p)
	}
	return filepath.Clean(p)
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
