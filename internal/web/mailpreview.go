package web

import (
	"net/http"
	"strings"
	"time"

	"github.com/mleczakm/domofon/internal/store"
)

// previewTTL is how long a preview of attaching an e-mail to an issue stays valid.
const previewTTL = 30 * time.Minute

type previewKey struct {
	kind                      string // "mail" (community administrator) or "ambiguous" (superadministrator)
	tenant, mail, issue, user int64
}

type previewNote struct {
	recipients int
	at         time.Time
}

// notePreview remembers that the user saw where an e-mail would go and how many people would be told.
func (s *Server) notePreview(k previewKey, recipients int) {
	s.previews.Store(k, previewNote{recipients, time.Now()})
}

// previewed reports whether the user saw the current preview: the same issue, the same number of recipients,
// not older than previewTTL. The server asks for it, so the rule holds without JavaScript too.
func (s *Server) previewed(k previewKey, recipients int) bool {
	v, ok := s.previews.Load(k)
	if !ok {
		return false
	}
	n := v.(previewNote)
	if time.Since(n.at) > previewTTL || n.recipients != recipients {
		s.previews.Delete(k)
		return false
	}
	return true
}

// mailPreviewPage is the data of mail_preview.html.
type mailPreviewPage struct {
	Action     string // where the confirmation is posted
	Back       string
	Tenant     string // slug, for the superadministrator's queue
	MailID     int64
	Number     int64
	Title      string
	Author     string
	Recipients int
	Closed     bool
	Excerpt    string
	Ambiguous  bool
}

// answerPreview gives the preview as JSON or as a page that asks for the confirmation.
func (s *Server) answerPreview(w http.ResponseWriter, r *http.Request, p mailPreviewPage, issue store.Issue) {
	if !strings.Contains(r.Header.Get("Accept"), "text/html") { // a script (fetch sends */*) gets JSON, a browser page gets the page
		writeJSON(w, http.StatusOK, map[string]any{
			"issue": issue.Number, "title": issue.Title, "recipients": p.Recipients,
			"author": p.Author, "closed": p.Closed, "entry_preview": p.Excerpt,
		})
		return
	}
	v := s.view(w, r, "Podgląd przypisania e-maila", p)
	s.render(w, r, http.StatusOK, "mail_preview.html", v)
}
