package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const sample = `{"limitId":"codex","secondary":{"usedPercent":90,"windowDurationMins":300,"resetsAt":4102444800},"primary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":4102444800}}`

func TestCheck(t *testing.T) {
	for _, test := range []struct {
		from, to string
		code     int
	}{
		{"90", "91", 1}, {"90", "90", 0}, {"90", "89", 0}, {"20", "99", 1}, {"90", "null", 2}, {"90", "101", 2}, {"90", "-1", 2}, {"300", "301", 2}, {"300", "10080", 2}, {"4102444800", "1", 2}, {"codex", "other", 2}, {`"primary"`, `"rateLimitReachedType":"blocked","primary"`, 2},
	} {
		var d limits
		if err := json.Unmarshal([]byte(strings.Replace(sample, test.from, test.to, 1)), &d.Single); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		code := run([]string{"check", "--json", "--min-remaining", "10"}, &out, &diag, func(context.Context) (limits, error) { return d, nil })
		var r result
		if code != test.code || json.Unmarshal(out.Bytes(), &r) != nil || r.Schema != 1 || (code == 0 && (r.Windows[0].Remaining < 10 || r.Windows[1].Minutes != 10080)) {
			t.Errorf("%+v: %d %s", test, code, out.String())
		}
	}
}

func TestArguments(t *testing.T) {
	for _, args := range []string{"", "check", "check --min-remaining -1", "check --min-remaining 101", "status --min-remaining 10", "check --min-remaining 1.5", "status extra"} {
		if run(strings.Fields(args), os.Stdout, os.Stderr, nil) != 64 {
			t.Fatal(args)
		}
	}
}

func TestExchange(t *testing.T) {
	var sent bytes.Buffer
	d, err := exchange(strings.NewReader(`{"id":1,"result":{}}
{"method":"notification"}
{"id":9,"error":{}}
{"id":2,"result":{"rateLimits":{"limitId":"other"},"rateLimitsByLimitId":{"other":{},"codex":`+sample+`}}}
`), &sent)
	if err != nil {
		t.Fatal(err)
	}
	if _, code := evaluate(d, time.Now(), 10); code != 0 {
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
	for _, bad := range []string{`{"id":1,"error":{"message":"private"}}`, `{"id":1,"result":null}`, "invalid"} {
		sent.Reset()
		if _, err := exchange(strings.NewReader(bad), &sent); err == nil || strings.Contains(err.Error(), "private") || strings.Contains(sent.String(), "initialized") {
			t.Fatal(bad)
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
