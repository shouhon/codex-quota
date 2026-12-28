package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

var invalid = errors.New("app-server の応答が無効です")

// npm の起動スクリプトを経由せず、終了を管理できる本体を直接起動する。
func executable() (string, error) {
	path, err := exec.LookPath("codex")
	if err != nil || runtime.GOOS != "windows" || filepath.Ext(path) == ".exe" {
		return path, err
	}
	base := filepath.Join(filepath.Dir(path), "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc")
	for _, dir := range []string{"bin", "codex"} {
		if p, e := exec.LookPath(filepath.Join(base, dir, "codex.exe")); e == nil {
			return p, nil
		}
	}
	return exec.LookPath("codex.exe")
}

func readLimits(ctx context.Context) (limits, error) {
	path, err := executable()
	if err != nil {
		return limits{}, err
	}
	return query(exec.CommandContext(ctx, path, "app-server"))
}

func query(cmd *exec.Cmd) (limits, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return limits{}, err
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return limits{}, err
	}
	defer out.Close()
	if err = cmd.Start(); err != nil {
		return limits{}, err
	}
	data, err := exchange(out, in)
	in.Close()
	out.Close()
	timer := time.AfterFunc(time.Second, func() { cmd.Process.Kill() })
	defer timer.Stop()
	cmd.Wait()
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
		var msg struct {
			ID     json.RawMessage
			Method string
			Error  json.RawMessage
			Result json.RawMessage
		}
		if json.Unmarshal(s.Bytes(), &msg) != nil {
			return invalid
		}
		if msg.Method != "" {
			continue
		}
		var got int
		if json.Unmarshal(msg.ID, &got) != nil || got != id {
			continue
		}
		if msg.Error != nil || len(msg.Result) == 0 || msg.Result[0] != '{' || json.Unmarshal(msg.Result, target) != nil {
			return invalid
		}
		return nil
	}
	return invalid
}
