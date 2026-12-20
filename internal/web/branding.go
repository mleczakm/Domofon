package web

import (
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/mleczakm/domofon/internal/store"
	"github.com/mleczakm/domofon/internal/theme"
)

// themeOf gives the style sheet, browser bar colour and cover URLs of a community.
func themeOf(t *store.Tenant) (css template.CSS, color, colorDark, cover, coverSmall string) {
	if t == nil {
		return "", "", "", "", ""
	}
	if seed, ok := theme.ParseSettings(t.Theme).Seed(); ok {
		if tok, ok := theme.Build(seed.Hex); ok {
			// the sheet is made only of generated #rrggbb values and fixed names, so it is safe as CSS
			css, color, colorDark = template.CSS(tok.CSS()), tok.ThemeColor, tok.ThemeColorDark
		}
	}
	if t.CoverVersion > 0 {
		cover = fmt.Sprintf("/%s/okladka/%d-large.jpg", t.Slug, t.CoverVersion)
		coverSmall = fmt.Sprintf("/%s/okladka/%d-small.jpg", t.Slug, t.CoverVersion)
		if plainSlug(t.Slug) { // the address goes into CSS, so only letters, digits and dashes
			css += template.CSS(fmt.Sprintf(`:root{--cover:url("%s");--cover-small:url("%s")}`, cover, coverSmall))
		}
	}
	return
}

func plainSlug(s string) bool {
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return s != ""
}

// coverImage serves a cover photo. It is public like the community's welcome page; the version in the
// name changes with every new photo, so browsers may keep it for a year.
func (s *Server) coverImage(w http.ResponseWriter, r *http.Request) {
	t := tenantFrom(r.Context())
	name := strings.TrimSuffix(chi.URLParam(r, "file"), ".jpg")
	v, size, ok := strings.Cut(name, "-")
	version, err := strconv.ParseInt(v, 10, 64)
	if !ok || err != nil || version != t.CoverVersion || version == 0 || size != "large" && size != "small" {
		http.NotFound(w, r)
		return
	}
	p, err := s.Store.CoverPath(t.ID, version, size)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	_, _ = io.Copy(w, f)
}

// saveCover takes a photo of the building (field photo), stores it without metadata and makes the palette.
func (s *Server) saveCover(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t, u := tenantFrom(ctx), userFrom(ctx)
	back := "/" + t.Slug + "/admin#wyglad"
	answer := func(status int, msg string) {
		if wantsJSON(r) {
			writeJSON(w, status, map[string]any{"ok": status < 300, "message": msg})
			return
		}
		s.setFlash(w, msg)
		http.Redirect(w, r, back, http.StatusSeeOther)
	}
	ok, _, err := s.Store.Throttle(ctx, "cover", strconv.FormatInt(t.ID, 10), 20, time.Hour)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !ok {
		answer(http.StatusTooManyRequests, "Za dużo zmian zdjęcia w krótkim czasie. Spróbuj za godzinę.")
		return
	}
	if r.MultipartForm == nil {
		r.Body = http.MaxBytesReader(w, r.Body, theme.MaxUploadBytes+(1<<20))
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			answer(http.StatusRequestEntityTooLarge, theme.ErrSize.Error())
			return
		}
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	file, _, err := r.FormFile("photo")
	if err != nil {
		answer(http.StatusBadRequest, "Wybierz zdjęcie budynku.")
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, theme.MaxUploadBytes+1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cover, err := theme.Process(data)
	if err != nil {
		if errors.Is(err, theme.ErrFormat) || errors.Is(err, theme.ErrSize) || errors.Is(err, theme.ErrSmall) {
			answer(http.StatusUnprocessableEntity, err.Error())
			return
		}
		s.fail(w, r, err)
		return
	}
	settings := theme.Settings{Seeds: cover.Seeds}
	if _, err := s.Store.SetCover(ctx, t.ID, cover.Large, cover.Small, settings.String()); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *u, store.ActSettings, store.User{}, "zmieniono: zdjęcie i kolory wspólnoty")
	answer(http.StatusOK, "Zapisano zdjęcie. Kolory wspólnoty dobrano na jego podstawie — możesz wybrać inny odcień.")
}

// pickColor chooses another colour found in the same photo (field pick: its position).
func (s *Server) pickColor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	settings := theme.ParseSettings(t.Theme)
	pick, err := strconv.Atoi(r.PostFormValue("pick"))
	if err != nil || pick < 0 || pick >= len(settings.Seeds) {
		s.setFlash(w, "Wybierz jeden z kolorów zdjęcia.")
		http.Redirect(w, r, "/"+t.Slug+"/admin#wyglad", http.StatusSeeOther)
		return
	}
	settings.Pick = pick
	if err := s.Store.SetTheme(ctx, t.ID, settings.String()); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *userFrom(ctx), store.ActSettings, store.User{}, "zmieniono: kolor wspólnoty")
	s.setFlash(w, "Zmieniono kolor wspólnoty.")
	http.Redirect(w, r, "/"+t.Slug+"/admin#wyglad", http.StatusSeeOther)
}

// removeCover brings back the default look.
func (s *Server) removeCover(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	t := tenantFrom(ctx)
	if err := s.Store.RemoveCover(ctx, t.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.Store.LogAdmin(ctx, t.ID, *userFrom(ctx), store.ActSettings, store.User{}, "zmieniono: usunięto zdjęcie wspólnoty")
	s.setFlash(w, "Usunięto zdjęcie. Wspólnota ma znowu domyślne kolory Domofonu.")
	http.Redirect(w, r, "/"+t.Slug+"/admin#wyglad", http.StatusSeeOther)
}

// swatches are the colours an administrator can choose from, for the admin page.
type swatch struct {
	Index  int
	Hex    string
	Share  int // percent of the photo
	Picked bool
}

func swatchesOf(t *store.Tenant) []swatch {
	s := theme.ParseSettings(t.Theme)
	out := make([]swatch, 0, len(s.Seeds))
	for i, seed := range s.Seeds {
		out = append(out, swatch{i, seed.Hex, int(seed.Share*100 + 0.5), i == s.Pick})
	}
	return out
}
