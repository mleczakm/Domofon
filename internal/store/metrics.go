package store

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// MinGroup is the smallest group a figure is shown for; smaller ones are hidden or merged.
const MinGroup = 5

// Measure is one aggregated figure.
type Measure struct {
	N           int      `json:"n"`
	Denominator int      `json:"denominator"`
	MedianHours *float64 `json:"median_hours"`
	Suppressed  bool     `json:"suppressed"`
}

// CategoryStat counts the issues of a category and the repeated ones.
type CategoryStat struct {
	Category   string `json:"category"`
	Issues     int    `json:"issues"`
	Repeats    int    `json:"repeats"`
	Suppressed bool   `json:"suppressed"`
}

// Metrics is the service statistics of a community for a period.
type Metrics struct {
	From, To time.Time `json:"-"`
	Issues   int       `json:"issues"`
	Excluded struct {
		NotDelivered int `json:"not_delivered"`
	} `json:"excluded"`
	FirstReply struct {
		Measure
	} `json:"first_reply"`
	Resolution struct {
		Measure
	} `json:"resolution"`
	Unanswered struct {
		N             int  `json:"n"`
		Denominator   int  `json:"denominator"`
		ThresholdDays int  `json:"threshold_days"`
		Suppressed    bool `json:"suppressed"`
	} `json:"unanswered"`
	Categories []CategoryStat `json:"categories"`
	MinGroup   int            `json:"min_group"`
}

// MarshalJSON leaves out the figures of a hidden group: no size, not even a zero.
func (c CategoryStat) MarshalJSON() ([]byte, error) {
	if c.Suppressed {
		return json.Marshal(struct {
			Category   string `json:"category"`
			Suppressed bool   `json:"suppressed"`
		}{c.Category, true})
	}
	type plain CategoryStat
	return json.Marshal(plain(c))
}

func median(v []float64) float64 {
	sort.Float64s(v)
	n := len(v)
	if n%2 == 1 {
		return v[n/2]
	}
	return (v[n/2-1] + v[n/2]) / 2
}

func measure(vals []float64, denominator int) Measure {
	m := Measure{N: len(vals), Denominator: denominator}
	switch {
	case len(vals) == 0:
	case len(vals) < MinGroup:
		// a small group is not shown at all, not even its size
		return Measure{Suppressed: true}
	default:
		x := median(vals)
		m.MedianHours = &x
	}
	return m
}

// MetricsOf computes the statistics of issues created in [from, to). Private issues are not counted at all
// and leave no trace in the result (not even their number), and figures built on fewer than MinGroup issues are hidden. An issue that has not been answered is never
// counted as a zero.
func (s *Store) MetricsOf(ctx context.Context, tenantID int64, from, to time.Time, unansweredDays int) (Metrics, error) {
	var m Metrics
	m.From, m.To, m.MinGroup = from, to, MinGroup
	m.Unanswered.ThresholdDays = unansweredDays
	rows, err := s.DB.QueryContext(ctx, `SELECT i.id, i.category, i.location, COALESCE(i.resolved_at, ''),
		COALESCE((SELECT MIN(e.sent_at) FROM entries e WHERE e.issue_id = i.id AND e.kind = 'to_manager' AND e.state = 'sent' AND e.delivery IN ('smtp', 'manual')), '')
		FROM issues i WHERE i.tenant_id = ? AND i.visibility = 'all' AND i.created_at >= ? AND i.created_at < ?`, tenantID, Format(from), Format(to))
	if err != nil {
		return m, err
	}
	type row struct {
		id                 int64
		category, location string
		resolved, sent     time.Time
	}
	var all []row
	for rows.Next() {
		var r row
		var res, sent string
		if err := rows.Scan(&r.id, &r.category, &r.location, &res, &sent); err != nil {
			_ = rows.Close()
			return m, err
		}
		if res != "" {
			r.resolved = ParseTime(res)
		}
		if sent != "" {
			r.sent = ParseTime(sent)
		}
		all = append(all, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return m, err
	}
	m.Issues = len(all)
	var first, resol []float64
	delivered := 0
	cats := map[string]*CategoryStat{}
	place := map[string]int{} // category + place -> issues
	for _, r := range all {
		if loc := strings.ToLower(strings.TrimSpace(r.location)); loc != "" {
			place[r.category+"\x00"+loc]++
		}
	}
	for _, r := range all {
		c := cats[r.category]
		if c == nil {
			c = &CategoryStat{Category: r.category}
			cats[r.category] = c
		}
		c.Issues++
		if loc := strings.ToLower(strings.TrimSpace(r.location)); loc != "" && place[r.category+"\x00"+loc] > 1 {
			c.Repeats++
		}
		if r.sent.IsZero() {
			m.Excluded.NotDelivered++
			continue
		}
		delivered++
		var reply string
		if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(MIN(created_at), '') FROM entries WHERE issue_id = ? AND kind = 'manager_reply' AND created_at >= ?`, r.id, Format(r.sent)).Scan(&reply); err != nil {
			return m, err
		}
		if reply != "" {
			first = append(first, ParseTime(reply).Sub(r.sent).Hours())
		} else if s.Now().Sub(r.sent) >= time.Duration(unansweredDays)*24*time.Hour {
			m.Unanswered.N++
		}
		if s.Now().Sub(r.sent) >= time.Duration(unansweredDays)*24*time.Hour {
			m.Unanswered.Denominator++
		}
		if !r.resolved.IsZero() && r.resolved.After(r.sent) {
			resol = append(resol, r.resolved.Sub(r.sent).Hours())
		}
	}
	if m.Unanswered.Denominator < MinGroup {
		m.Unanswered.N, m.Unanswered.Denominator = 0, 0
		m.Unanswered.Suppressed = true
	}
	m.FirstReply.Measure = measure(first, delivered)
	m.Resolution.Measure = measure(resol, delivered)
	// small categories are merged so that nobody can be picked out
	other := CategoryStat{Category: "pozostałe"}
	for _, c := range cats {
		if c.Issues < MinGroup {
			other.Issues += c.Issues
			other.Repeats += c.Repeats
			continue
		}
		m.Categories = append(m.Categories, *c)
	}
	sort.Slice(m.Categories, func(a, b int) bool { return m.Categories[a].Category < m.Categories[b].Category })
	if other.Issues > 0 {
		if other.Issues < MinGroup {
			other.Suppressed, other.Issues, other.Repeats = true, 0, 0
		}
		m.Categories = append(m.Categories, other)
	}
	if m.Categories == nil {
		m.Categories = []CategoryStat{}
	}
	return m, nil
}
