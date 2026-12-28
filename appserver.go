package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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

// npmの起動スクリプトを経由せず、終了を管理できる本体を直接起動する。
func executable() (string, error) {
	return resolveExecutable(runtime.GOOS, exec.LookPath)
}

func resolveExecutable(goos string, lookPath func(string) (string, error)) (string, error) {
	path, err := lookPath("codex")
	if err != nil {
		return "", errNotFound
	}
	if goos != "windows" || strings.EqualFold(filepath.Ext(path), ".exe") {
		return path, nil
	}
	dir := filepath.Dir(path)
	bases := []string{
		filepath.Join(dir, "node_modules", "@openai", "codex", "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc"),
		filepath.Join(dir, "node_modules", "@openai", "codex-win32-x64", "vendor", "x86_64-pc-windows-msvc"),
	}
	for _, base := range bases {
		for _, sub := range []string{"bin", "codex"} {
			if p, e := lookPath(filepath.Join(base, sub, "codex.exe")); e == nil {
				return p, nil
			}
		}
	}
	p, err := lookPath("codex.exe")
	if err != nil {
		return "", errNotFound
	}
	return p, nil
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
