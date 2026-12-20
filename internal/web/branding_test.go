package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	gomail "net/mail"
	"net/url"
	"strings"
	"testing"

	"github.com/mleczakm/domofon/internal/store"
)

func (b *browser) uploadCover(path string, data []byte) (int, map[string]any) {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("_csrf", b.csrf())
	fw, _ := mw.CreateFormFile("photo", "blok.jpg")
	_, _ = fw.Write(data)
	_ = mw.Close()
	req, _ := http.NewRequest(http.MethodPost, b.e.ts.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	resp, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

func brickWall(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 900, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 900; x++ {
			c := color.RGBA{110, 165, 220, 255}
			if y > 200 {
				c = color.RGBA{165, 72, 50, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCommunityPhotoGivesItsColoursAndBackground(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	// a resident may not change the look
	if code, _ := tw.jan.uploadCover("/dom/admin/wyglad", brickWall(t)); code != http.StatusForbidden {
		t.Fatalf("resident: %d", code)
	}
	if code, out := tw.admin.uploadCover("/dom/admin/wyglad", []byte("<svg onload=alert(1)>")); code != http.StatusUnprocessableEntity {
		t.Fatalf("not a photo: %d %v", code, out)
	}
	if code, out := tw.admin.uploadCover("/dom/admin/wyglad", brickWall(t)); code != http.StatusOK {
		t.Fatalf("upload: %d %v", code, out)
	}
	ten, _ := e.st.TenantBySlug(t.Context(), "dom")
	if ten.CoverVersion != 1 || !strings.Contains(ten.Theme, "seeds") {
		t.Fatalf("stored: %+v", ten)
	}
	_, page := tw.jan.get("/dom/")
	if !strings.Contains(page, "--brand:#") || !strings.Contains(page, `--cover:url("/dom/okladka/1-large.webp")`) || !strings.Contains(page, `class="cover-hero"`) {
		t.Fatal("the community page has no palette or cover")
	}
	if !strings.Contains(page, `<meta name="robots" content="noindex, nofollow">`) {
		t.Fatal("community pages must stay out of search engines")
	}
	// the cover is public, cached for long and stripped of metadata
	resp, body := e.browser().raw("/dom/okladka/1-small.webp")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/webp" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("cover: %d %v", resp.StatusCode, resp.Header)
	}
	if bytes.Contains(body, []byte("Exif")) {
		t.Fatal("EXIF in the stored cover")
	}
	if resp, _ := e.browser().raw("/dom/okladka/0-small.webp"); resp.StatusCode != http.StatusNotFound {
		t.Fatal("an old or made-up version must not be served")
	}
	// another colour from the same photo
	before := page[strings.Index(page, "--brand:#") : strings.Index(page, "--brand:#")+16]
	tw.admin.post("/dom/admin/wyglad/kolor", url.Values{"pick": {"1"}})
	_, page = tw.jan.get("/dom/")
	if after := page[strings.Index(page, "--brand:#") : strings.Index(page, "--brand:#")+16]; after == before {
		t.Fatalf("colour not changed: %s", after)
	}
	tw.admin.post("/dom/admin/wyglad/kolor", url.Values{"pick": {"9"}}) // ignored
	// a new photo replaces the old one in the database: still one row per size
	tw.admin.uploadCover("/dom/admin/wyglad", brickWall(t))
	if n := e.count(`SELECT COUNT(*) FROM tenant_covers WHERE tenant_id = ?`, ten.ID); n != 2 {
		t.Fatalf("cover rows: %d", n)
	}
	if resp, _ := e.browser().raw("/dom/okladka/1-small.webp"); resp.StatusCode != http.StatusNotFound {
		t.Fatal("the previous version must not be served")
	}
	// back to the default look
	tw.admin.post("/dom/admin/wyglad/usun", url.Values{})
	_, page = tw.jan.get("/dom/")
	if strings.Contains(page, "--brand:#") || strings.Contains(page, "okladka") || e.count(`SELECT COUNT(*) FROM tenant_covers`) != 0 {
		t.Fatal("default look not restored")
	}
	var n int
	_ = e.st.DB.QueryRow(`SELECT COUNT(*) FROM admin_log WHERE detail LIKE '%wspólnoty%' AND action = ?`, store.ActSettings).Scan(&n)
	if n < 3 {
		t.Fatalf("admin log: %d", n)
	}
}

func TestPublicPagesAreReadyForSearchEngines(t *testing.T) {
	e := newEnv(t)
	b := e.browser()
	_, page := b.get("/")
	for _, want := range []string{`<meta name="description"`, `<link rel="canonical"`, `property="og:image"`, `application/ld+json`, `/static/app.css?v=` + assetVersion} {
		if !strings.Contains(page, want) {
			t.Errorf("landing lacks %s", want)
		}
	}
	if strings.Contains(page, "noindex") {
		t.Error("landing must be indexable")
	}
	_, robots := b.get("/robots.txt")
	if !strings.Contains(robots, "Disallow: /\n") || !strings.Contains(robots, "Allow: /$") || !strings.Contains(robots, "Sitemap: ") {
		t.Errorf("robots: %s", robots)
	}
	if _, sm := b.get("/sitemap.xml"); !strings.Contains(sm, "<loc>") || !strings.Contains(sm, "polityka-prywatnosci") {
		t.Errorf("sitemap: %s", sm)
	}
	resp, _ := b.raw("/static/app.css?v=" + assetVersion)
	if !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("fingerprinted asset: %s", resp.Header.Get("Cache-Control"))
	}
}

func TestSignInPageSaysWhereYouAreAndKeepsTheEmail(t *testing.T) {
	e := newEnv(t)
	e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	b := e.browser()
	_, page := b.get("/logowanie?dalej=/dom/")
	if !strings.Contains(page, "Logujesz się do Domofonu wspólnoty") || !strings.Contains(page, `href="/dom/rejestracja"`) {
		t.Fatal("no community context")
	}
	if strings.Contains(page, `>Zaloguj się</a>`) || !strings.Contains(page, "Nie możesz się zalogować?") || !strings.Contains(page, `data-busy-text="Logowanie…"`) {
		t.Fatal("a task page keeps the header link, or lacks help")
	}
	if _, page := b.get("/logowanie"); !strings.Contains(page, "Jedno konto działa we wszystkich wspólnotach") {
		t.Fatal("general sign-in not explained")
	}
	code, page := b.post("/logowanie", url.Values{"email": {"nikt@example.com"}, "password": {"zle-haslo-123"}, "dalej": {"/dom/"}})
	if code != http.StatusUnauthorized || !strings.Contains(page, "Nieprawidłowy e-mail lub hasło.") || !strings.Contains(page, `value="nikt@example.com"`) || !strings.Contains(page, "data-focus-on-load") {
		t.Fatalf("error: %d", code)
	}
}

func TestEveryMailHasTheFrameAndRepliesQuotingItStayClean(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	var raw string
	for _, m := range e.transport.msgs {
		if strings.Contains(string(m), "administrator24") {
			raw = string(m)
		}
	}
	msg, err := gomail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if mt, _, _ := mime.ParseMediaType(msg.Header.Get("Content-Type")); mt != "multipart/alternative" {
		t.Fatalf("manager mail: %s", mt)
	}
	decoded, _ := io.ReadAll(quotedprintable.NewReader(strings.NewReader(raw)))
	for _, want := range []string{"Domofon · Dom", "Treść zgłoszenia: Brama garażowa", "Aplikacja autorstwa Michała Mleczki.pl: https://mleczakm.github.io", `href="https://mleczakm.github.io"`} {
		if !bytes.Contains(decoded, []byte(want)) {
			t.Errorf("manager mail lacks %q", want)
		}
	}
	// the manager answers; his client quotes our whole framed message below
	quoted := ""
	for _, l := range strings.Split(string(decoded), "\n") {
		quoted += "> " + strings.TrimRight(l, "\r") + "\r\n"
	}
	reply := "From: Zarządca <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Brama garażowa\r\nMessage-ID: <r1@administrator24.pl>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Serwis bramy w środę.\r\n\r\nW dniu pon., 21 gru 2026 o 10:00 Jan <sprawy@domofon.mleczki.pl>\r\nnapisał(a):\r\n" + quoted
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", reply); code != http.StatusOK || !strings.Contains(out, "matched") {
		t.Fatalf("reply: %d %s", code, out)
	}
	var body string
	_ = e.st.DB.QueryRow(`SELECT body FROM entries WHERE kind = 'manager_reply'`).Scan(&body)
	if strings.TrimSpace(body) != "Serwis bramy w środę." {
		t.Fatalf("reply kept the quote: %q", body)
	}
	// residents' notices have the same frame
	e.flush()
	framed := 0
	for _, m := range e.transport.msgs {
		if strings.Contains(string(m), "jan@dom.example.com") || strings.Contains(string(m), "To: jan") {
			d, _ := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(m)))
			if bytes.Contains(d, []byte("Domofon · Dom")) && bytes.Contains(d, []byte("Michała Mleczki.pl")) {
				framed++
			}
		}
	}
	if framed == 0 {
		t.Fatal("no framed mail to the resident")
	}
}
