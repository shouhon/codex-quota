package main

import "time"

type limits struct {
	ByID   map[string]snapshot `json:"rateLimitsByLimitId"`
	Single snapshot            `json:"rateLimits"`
}
type snapshot struct {
	ID                 *string `json:"limitId"`
	Primary, Secondary *rawWindow
	Reached            *string `json:"rateLimitReachedType"`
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

func evaluate(data limits, now time.Time, minLeft int) (result, int) {
	r := result{Schema: 1, Status: "unknown", Source: "codex_app_server", ID: "codex", Checked: now}
	s := data.Single
	if data.ByID != nil {
		s = data.ByID[r.ID]
	} else if s.ID == nil {
		return r, 2
	}
	if s.ID != nil && *s.ID != r.ID {
		return r, 2
	}
	var seen [2]bool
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
			continue
		}
		seen[i] = true
		if w.Used == nil || *w.Used < 0 || *w.Used > 100 || w.Reset <= now.Unix() || w.Reset > 253402300799 {
			continue
		}
		r.Windows[i] = &window{w.Minutes, *w.Used, 100 - *w.Used, time.Unix(w.Reset, 0).UTC()}
	}
	a, b := r.Windows[0], r.Windows[1]
	if a == nil || b == nil || (s.Reached != nil && a.Remaining > 0 && b.Remaining > 0) {
		return r, 2
	}
	if a.Remaining < minLeft || b.Remaining < minLeft {
		r.Status = "low"
		return r, 1
	}
	r.Status = "ok"
	return r, 0
}
