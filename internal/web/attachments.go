package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/mleczakm/domofon/internal/files"
	"github.com/mleczakm/domofon/internal/store"
)

type attachmentJSON struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	MIME  string `json:"mime"`
	Size  int64  `json:"size"`
	Image bool   `json:"image"`
	URL   string `json:"url"`
}

func (s *Server) attachmentJSON(slug string, a store.Attachment) attachmentJSON {
	return attachmentJSON{ID: a.ID, Name: a.Name, MIME: a.MIME, Size: a.Size, Image: a.Image(),
		URL: fmt.Sprintf("/%s/zalaczniki/%d", slug, a.ID)}
}

// uploadAttachment takes one file from a member. The file is checked and cleaned at once and waits,
// private to its uploader, until a message uses it; unused files are removed after a day.
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	ok, wait, err := s.Store.Throttle(ctx, "upload", strconv.FormatInt(u.ID, 10), 30, time.Hour)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "Za dużo plików w krótkim czasie. Spróbuj za chwilę.", "wait": int(wait.Seconds()) + 1})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, files.MaxUpload+(1<<20))
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": files.ErrTooBig.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nie udało się odebrać pliku."})
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Wybierz plik do dołączenia."})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, files.MaxUpload+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nie udało się odczytać pliku."})
		return
	}
	if len(data) > files.MaxUpload {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": files.ErrTooBig.Error()})
		return
	}
	clean, err := files.Sanitize(hdr.Filename, data)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error()})
		return
	}
	a, err := s.Store.SaveUpload(ctx, t.ID, *u, clean.Name, clean.MIME, clean.Data)
	var refused store.ErrAttachment
	if errors.As(err, &refused) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": refused.Error()})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.attachmentJSON(t.Slug, a))
}

// removeAttachment drops a file the person uploaded and has not used.
func (s *Server) removeAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err := s.Store.DeletePending(ctx, tenantFrom(ctx).ID, id, userFrom(ctx).ID); err != nil {
		if isNotFound(err) {
			s.notFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// downloadAttachment serves a file to somebody who may see its issue. The browser is told not to guess
// the type and to treat the file as inert: a sandboxed, script-less document.
func (s *Server) downloadAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	a, private, err := s.Store.AttachmentFor(ctx, tenantFrom(ctx).ID, id, userFrom(ctx).ID)
	if err != nil {
		if isNotFound(err) {
			s.notFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	data, err := s.Store.ReadAttachment(a)
	if err != nil {
		s.Log.Error("attachment file", "id", a.ID, "err", err)
		s.notFound(w, r)
		return
	}
	h := w.Header()
	ct := a.MIME
	if strings.HasPrefix(ct, "text/") {
		ct += "; charset=utf-8"
	}
	h.Set("Content-Type", ct)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; style-src 'unsafe-inline'")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	disp := "attachment"
	if a.Image() && r.URL.Query().Get("pobierz") == "" {
		disp = "inline"
	}
	h.Set("Content-Disposition", disp+"; filename*=UTF-8''"+url.PathEscape(a.Name))
	if private {
		h.Set("Cache-Control", "private, no-store")
	} else {
		h.Set("Cache-Control", "private, max-age=3600")
	}
	h.Set("ETag", `"`+a.SHA256+`"`)
	if r.Header.Get("If-None-Match") == h.Get("ETag") && !private {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(data)
}

// attachmentIDs reads the files a form wants to attach (repeated field "attachment").
func attachmentIDs(r *http.Request) []int64 {
	var ids []int64
	for _, v := range r.PostForm["attachment"] {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}
