package main

import (
	"fmt"
	"strings"
	"time"
)

type limits struct {
	ByID   map[string]snapshot `json:"rateLimitsByLimitId"`
	Single snapshot            `json:"rateLimits"`
}
type snapshot struct {
	ID        *string    `json:"limitId"`
	Primary   *rawWindow `json:"primary"`
	Secondary *rawWindow `json:"secondary"`
	Reached   *string    `json:"rateLimitReachedType"`
}
type rawWindow struct {
	Minutes int   `json:"windowDurationMins"`
	Used    *int  `json:"usedPercent"`
	Reset   int64 `json:"resetsAt"`
}
type window struct {
	Minutes   int       `json:"duration_minutes"`
	Used      int       `json:"used_percent"`
	Remaining int       `json:"remaining_percent"`
	Reset     time.Time `json:"resets_at"`
}
type result struct {
	Schema  int        `json:"schema_version"`
	Status  string     `json:"status"`
	Source  string     `json:"source"`
	ID      string     `json:"limit_id"`
	Checked time.Time  `json:"checked_at"`
	Windows [2]*window `json:"windows"`
}

var windowNames = [2]string{"5時間枠", "週次枠"}

func evaluate(data limits, now time.Time, minLeft int) (result, int, string) {
	r := result{Schema: 1, Status: "unknown", Source: "codex_app_server", ID: "codex", Checked: now}
	s := data.Single
	if data.ByID != nil {
		var ok bool
		s, ok = data.ByID[r.ID]
		if !ok {
			return r, 2, "利用枠を判定できません（対象limitId \"codex\" の情報がありません）。"
		}
	} else if s.ID == nil {
		return r, 2, "利用枠を判定できません（limitIdが未指定です）。"
	}
	if s.ID != nil && *s.ID != r.ID {
		return r, 2, "利用枠を判定できません（対象limitId \"codex\" の情報がありません）。"
	}
	var seen [2]bool
	var reasons [2]string
	for _, w := range []*rawWindow{s.Primary, s.Secondary} {
		if w == nil {
			continue
		}
		i := 0
		switch w.Minutes {
		case 300:
		case 10080:
			i = 1
		default:
			continue
		}
		if seen[i] {
			r.Windows[i] = nil
			reasons[i] = windowNames[i] + "のデータが重複しています"
			continue
		}
		seen[i] = true
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 {
			reasons[i] = windowNames[i] + "の使用率が未取得または範囲外です"
			continue
		}
		if w.Reset <= now.Unix() || w.Reset > 253402300799 {
			reasons[i] = windowNames[i] + "のリセット日時が過去または無効です"
			continue
		}
		r.Windows[i] = &window{w.Minutes, *w.Used, 100 - *w.Used, time.Unix(w.Reset, 0).UTC()}
	}
	for i := range r.Windows {
		if !seen[i] {
			reasons[i] = windowNames[i] + "の情報がありません"
		}
	}
	a, b := r.Windows[0], r.Windows[1]
	if a == nil || b == nil {
		var missing []string
		for _, reason := range reasons {
			if reason != "" {
				missing = append(missing, reason)
			}
		}
		return r, 2, "利用枠を判定できません（" + strings.Join(missing, "、") + "）。"
	}
	if s.Reached != nil && *s.Reached != "" && a.Remaining > 0 && b.Remaining > 0 {
		return r, 2, "利用枠を判定できません（制限到達の状態と残量が矛盾しています）。"
	}
	var low []string
	if a.Remaining < minLeft {
		low = append(low, fmt.Sprintf("%s: 残り%d%%", windowNames[0], a.Remaining))
	}
	if b.Remaining < minLeft {
		low = append(low, fmt.Sprintf("%s: 残り%d%%", windowNames[1], b.Remaining))
	}
	if len(low) > 0 {
		r.Status = "low"
		return r, 1, fmt.Sprintf("残量が指定値(%d%%)を下回っています（%s）。", minLeft, strings.Join(low, "、"))
	}
	r.Status = "ok"
	return r, 0, ""
}
