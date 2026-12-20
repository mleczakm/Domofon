package web

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// statistics shows the service figures of the community; administrators only (route group).
func (s *Server) statistics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	now := s.Store.Now()
	from, to := now.AddDate(0, 0, -90), now.Add(time.Second)
	parse := func(v string, def time.Time, endOfDay bool) (time.Time, bool) {
		if v == "" {
			return def, true
		}
		d, err := time.ParseInLocation("2006-01-02", v, warsaw)
		if err != nil {
			return def, false
		}
		if endOfDay {
			d = d.AddDate(0, 0, 1)
		}
		return d.UTC(), true
	}
	var ok1, ok2 bool
	if from, ok1 = parse(r.URL.Query().Get("from"), from, false); !ok1 {
		jsonError(w, http.StatusUnprocessableEntity, "from", "Data początkowa ma format RRRR-MM-DD.")
		return
	}
	if to, ok2 = parse(r.URL.Query().Get("to"), to, true); !ok2 {
		jsonError(w, http.StatusUnprocessableEntity, "to", "Data końcowa ma format RRRR-MM-DD.")
		return
	}
	days := 7
	if v := r.URL.Query().Get("unanswered_days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			jsonError(w, http.StatusUnprocessableEntity, "unanswered_days", "Próg to liczba dni od 1 do 365.")
			return
		}
		days = n
	}
	m, err := s.Store.MetricsOf(ctx, t.ID, from, to, days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="statystyki.csv"`)
		c := csv.NewWriter(w)
		f := func(v *float64) string {
			if v == nil {
				return ""
			}
			return fmt.Sprintf("%.1f", *v)
		}
		// a hidden group shows neither its size nor any figure
		num := func(hidden bool, n int) string {
			if hidden {
				return ""
			}
			return fmt.Sprint(n)
		}
		_ = c.Write([]string{"miara", "n", "mianownik", "mediana_godzin", "ukryte"})
		_ = c.Write([]string{"pierwsza_odpowiedz", num(m.FirstReply.Suppressed, m.FirstReply.N), num(m.FirstReply.Suppressed, m.FirstReply.Denominator), f(m.FirstReply.MedianHours), fmt.Sprint(m.FirstReply.Suppressed)})
		_ = c.Write([]string{"rozwiazanie", num(m.Resolution.Suppressed, m.Resolution.N), num(m.Resolution.Suppressed, m.Resolution.Denominator), f(m.Resolution.MedianHours), fmt.Sprint(m.Resolution.Suppressed)})
		_ = c.Write([]string{"bez_odpowiedzi", num(m.Unanswered.Suppressed, m.Unanswered.N), num(m.Unanswered.Suppressed, m.Unanswered.Denominator), "", fmt.Sprint(m.Unanswered.Suppressed)})
		for _, cat := range m.Categories {
			_ = c.Write([]string{"kategoria:" + cat.Category, num(cat.Suppressed, cat.Issues), num(cat.Suppressed, cat.Repeats), "", fmt.Sprint(cat.Suppressed)})
		}
		c.Flush()
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": from.Format(time.RFC3339), "to": to.Format(time.RFC3339), "metrics": m})
}
