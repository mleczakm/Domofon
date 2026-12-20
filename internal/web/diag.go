package web

import (
	"net/http"
	"strconv"
	"time"
)

type diagCheck struct {
	Key    string `json:"key"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// diagnostics is the operational view for the administrators of a community. It never shows another
// community's data and no paths, hosts or secrets; /healthz stays the public, detail-free check.
func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	d, err := s.Store.DiagnosticsOf(ctx, t.ID, s.dailyLimit())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	checks := []diagCheck{
		{"queue", !d.Blocked && d.Failed == 0 && d.Unsure == 0, queueDetail(d.Blocked, d.OldestOverdueMinutes, d.Failed, d.Unsure)},
		{"mail_limit", d.DailyLimit == 0 || d.SentToday < d.DailyLimit*9/10, "Wysłano w ciągu doby: " + strconv.Itoa(d.SentToday) + " z " + strconv.Itoa(d.DailyLimit)},
		{"backup", d.BackupState == "ok", map[string]string{"ok": "Kopia jest świeża.", "stale": "Ostatnia kopia jest starsza niż 36 godzin.", "unknown": "Brak danych o kopii zapasowej."}[d.BackupState]},
		{"jobs", d.JobsFailed == 0, strconv.Itoa(d.JobsFailed) + " zadań w tle zakończyło się błędem."},
	}
	mail := map[string]any{"sent_today": d.SentToday, "daily_limit": d.DailyLimit}
	if d.DailyLimit > 0 {
		mail["remaining"] = max(0, d.DailyLimit-d.SentToday)
	} else {
		mail["remaining"] = nil
	}
	queue := map[string]any{"pending": d.Pending, "retrying": d.Retrying, "failed": d.Failed, "unsure": d.Unsure, "blocked": d.Blocked, "oldest_overdue_minutes": d.OldestOverdueMinutes}
	if !d.OldestOverdueAt.IsZero() {
		queue["oldest_overdue_at"] = d.OldestOverdueAt.UTC().Format(time.RFC3339)
	}
	backup := map[string]any{"state": d.BackupState}
	if !d.BackupAt.IsZero() {
		backup["last_at"] = d.BackupAt.UTC().Format(time.RFC3339)
		backup["age_hours"] = int(s.Store.Now().Sub(d.BackupAt).Hours())
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": queue, "mail": mail, "data": map[string]any{"db_bytes": d.DBBytes, "files_bytes": d.FilesBytes},
		"backup": backup, "jobs": map[string]any{"failed": d.JobsFailed, "pending": d.JobsPending}, "checks": checks})
}

func (s *Server) dailyLimit() int { return s.Cfg.MailDailyLimit }

func queueDetail(blocked bool, minutes, failed, unsure int) string {
	switch {
	case blocked:
		return "Kolejka stoi: najstarsza wiadomość czeka " + strconv.Itoa(minutes) + " min."
	case failed > 0:
		return strconv.Itoa(failed) + " wiadomości nie udało się wysłać."
	case unsure > 0:
		return strconv.Itoa(unsure) + " wiadomości o niepewnym dostarczeniu wymaga decyzji."
	}
	return "Kolejka działa."
}
