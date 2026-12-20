package store

import (
	"context"
	"sort"
	"strings"
	"unicode"
)

var polishFold = strings.NewReplacer("ą", "a", "ć", "c", "ę", "e", "ł", "l", "ń", "n", "ó", "o", "ś", "s", "ź", "z", "ż", "z")

// stopWords are too common to say that two issues are about the same thing.
var stopWords = map[string]bool{
	"nie": true, "jest": true, "sie": true, "przy": true, "dla": true, "nad": true, "pod": true, "bez": true, "oraz": true,
	"dziala": true, "dzialaja": true, "prosze": true, "dzien": true, "dobry": true, "ale": true, "tez": true, "juz": true,
	"sprawa": true, "problem": true, "temat": true, "this": true, "budynek": true, "budynku": true,
}

// stemWords turns text into comparable word stems: lower case, without Polish letters, first five letters.
func stemWords(s string) map[string]bool {
	out := map[string]bool{}
	f := polishFold.Replace(strings.ToLower(s))
	for _, w := range strings.FieldsFunc(f, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) < 3 || stopWords[w] {
			continue
		}
		if r := []rune(w); len(r) > 5 {
			w = string(r[:5])
		}
		out[w] = true
	}
	return out
}

func overlap(a, b map[string]bool) int {
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	return n
}

// SimilarIssue is a suggestion shown while somebody writes a new issue.
type SimilarIssue struct {
	Issue Issue
	Score int
	Mine  bool
}

// Similar returns at most limit open issues of the community that look like the one being written, among
// those the viewer may see. It uses the same visibility rule as the list: other people's private issues are
// never returned.
func (s *Store) Similar(ctx context.Context, tenantID, viewerID int64, title, category, location string, limit int) ([]SimilarIssue, error) {
	words := stemWords(title)
	if len([]rune(strings.TrimSpace(title))) < 4 || len(words) == 0 {
		return nil, nil
	}
	rows, err := s.DB.QueryContext(ctx, issueSelect+` WHERE i.tenant_id = ?`+visible+` AND i.status != 'closed' ORDER BY i.last_activity_at DESC LIMIT 300`,
		viewerID, viewerID, tenantID, viewerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	loc := stemWords(location)
	var out []SimilarIssue
	for rows.Next() {
		i, err := scanIssue(rows)
		if err != nil {
			return nil, err
		}
		t := overlap(words, stemWords(i.Title))
		if t == 0 {
			continue
		}
		score := t * 4
		if category != "" && i.Category == category {
			score += 2
		}
		if len(loc) > 0 {
			score += overlap(loc, stemWords(i.Location+" "+i.Title)) * 2
		}
		out = append(out, SimilarIssue{Issue: i, Score: score, Mine: i.AuthorID == viewerID})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Score != out[b].Score {
			return out[a].Score > out[b].Score
		}
		return out[a].Issue.Number > out[b].Issue.Number
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
