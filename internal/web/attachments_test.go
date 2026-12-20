package web

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	gomail "net/mail"

	"github.com/mleczakm/domofon/internal/store"
)

func photo(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 99, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	// with an EXIF block that carries a location
	seg := append([]byte("Exif\x00\x00MM\x00*\x00\x00\x00\x08\x00\x00\x00\x00\x00\x00"), []byte("GPS 52.2297N 21.0122E")...)
	n := len(seg) + 2
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1, byte(n >> 8), byte(n)}
	out = append(out, seg...)
	return append(out, b.Bytes()[2:]...)
}

const tinyPDF = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< >>\n%%EOF\n"

func (b *browser) upload(path, filename string, data []byte) (int, map[string]any) {
	b.e.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("_csrf", b.csrf())
	fw, _ := mw.CreateFormFile("file", filename)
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

func (b *browser) raw(path string) (*http.Response, []byte) {
	b.e.t.Helper()
	resp, err := b.c.Get(b.e.ts.URL + path)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func id(v any) string { return strconv.FormatInt(int64(v.(float64)), 10) }

func TestAttachmentUploadSendAndDownload(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")

	code, up := tw.jan.upload("/dom/zalaczniki", "../../Dach.JPG", photo(t, 60, 40))
	if code != http.StatusCreated || up["name"] != "Dach.webp" || up["mime"] != "image/webp" {
		t.Fatalf("upload: %d %v", code, up)
	}
	code, pdf := tw.jan.upload("/dom/zalaczniki", "protokol.pdf", []byte(tinyPDF))
	if code != http.StatusCreated {
		t.Fatalf("pdf: %d %v", code, pdf)
	}
	// a pending file is private to its uploader
	if resp, _ := tw.marta.raw(up["url"].(string)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a neighbour opened a pending file: %d", resp.StatusCode)
	}
	resp, body := tw.jan.raw(up["url"].(string))
	if resp.StatusCode != http.StatusOK || bytes.Contains(body, []byte("GPS 52")) {
		t.Fatalf("own pending file: %d, metadata kept: %v", resp.StatusCode, bytes.Contains(body, []byte("GPS 52")))
	}

	// the issue carries both files
	form := url.Values{"title": {"Dach przecieka"}, "category": {"usterka"}, "visibility": {"all"}, "body": {"Zdjęcie i protokół w załączniku."}, "delay": {"now"},
		"attachment": {id(up["id"]), id(pdf["id"])}}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	e.flush()
	entries, err := e.st.Entries(context.Background(), tw.tenant.ID, tw.issue(1).ID, 0)
	if err != nil || len(entries[0].Attachments) != 2 {
		t.Fatalf("entry attachments: %+v %v", entries, err)
	}
	// the mail to the manager is multipart with both files, cleaned
	var msg []byte
	for _, m := range e.transport.msgs {
		if strings.Contains(string(m), "administrator24") {
			msg = m
		}
	}
	parsed, err := gomail.ReadMessage(bytes.NewReader(msg))
	if err != nil {
		t.Fatal(err)
	}
	mt, params, _ := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if mt != "multipart/mixed" {
		t.Fatalf("content type %s", mt)
	}
	mr := multipart.NewReader(parsed.Body, params["boundary"])
	var names []string
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		if fn := p.FileName(); fn != "" {
			names = append(names, fn)
			raw, _ := io.ReadAll(p)
			dec, derr := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(raw), "\r\n", ""))
			if derr != nil || (strings.HasSuffix(fn, ".webp") && bytes.Contains(dec, []byte("GPS 52"))) {
				t.Fatalf("attachment %s: %v / metadata present", fn, derr)
			}
		}
	}
	if strings.Join(names, ",") != "Dach.webp,protokol.pdf" {
		t.Fatalf("attached names: %v", names)
	}
	// used files are no longer pending: they cannot be attached again
	form.Set("title", "Druga sprawa")
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusUnprocessableEntity {
		t.Fatalf("reused files: %d", code)
	}
	// neighbours open the file of a community issue with the safe headers
	resp, body = tw.marta.raw(up["url"].(string))
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") || resp.Header.Get("Content-Type") != "image/webp" ||
		!strings.HasPrefix(resp.Header.Get("Content-Disposition"), "inline") || len(body) == 0 {
		t.Fatalf("download: %d %v", resp.StatusCode, resp.Header)
	}
	resp, _ = tw.marta.raw(pdf["url"].(string))
	if !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("pdf must be downloaded, not shown: %s", resp.Header.Get("Content-Disposition"))
	}
	// another community, and anonymous visitors, get nothing
	other := e.town("inna", "zarzadca@administrator24.pl", "", "admin@inna.example.com")
	if resp, _ := other.marta.raw("/inna/zalaczniki/" + id(up["id"])); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("another community: %d", resp.StatusCode)
	}
	anon := e.browser()
	if resp, _ := anon.raw("/dom/zalaczniki/" + id(up["id"])); resp.Header.Get("Content-Type") == "image/jpeg" {
		t.Fatal("anonymous download")
	}
}

func TestPrivateIssueFilesAreForItsAuthorOnly(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	_, up := tw.jan.upload("/dom/zalaczniki", "faktura.pdf", []byte(tinyPDF))
	form := url.Values{"title": {"Prywatne rozliczenie"}, "category": {"rozliczenia"}, "visibility": {"private"}, "body": {"Faktura w załączniku."}, "delay": {"1h"}, "attachment": {id(up["id"])}}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	for name, b := range map[string]*browser{"neighbour": tw.marta, "admin": tw.admin} {
		if resp, _ := b.raw(up["url"].(string)); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s opened a private file: %d", name, resp.StatusCode)
		}
	}
	resp, _ := tw.jan.raw(up["url"].(string))
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("author: %d %s", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
}

func TestAttachmentLimitsAndRefusals(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	for name, data := range map[string][]byte{"skrypt.js": []byte("alert(1)"), "x.html": []byte("<script>1</script>"), "a.exe": []byte("MZ\x90\x00\x03"), "pusty.jpg": nil} {
		if code, out := tw.jan.upload("/dom/zalaczniki", name, data); code != http.StatusUnprocessableEntity || out["error"] == "" {
			t.Fatalf("%s: %d %v", name, code, out)
		}
	}
	if code, _ := tw.jan.upload("/dom/zalaczniki", "duzy.pdf", append([]byte(tinyPDF), make([]byte, 6<<20)...)); code != http.StatusUnprocessableEntity {
		t.Fatalf("over 5 MB: %d", code)
	}
	if code, _ := tw.jan.upload("/dom/zalaczniki", "ogromny.pdf", make([]byte, 14<<20)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the upload limit: %d", code)
	}
	// at most three per message
	var ids []string
	for i := 0; i < 4; i++ {
		_, up := tw.jan.upload("/dom/zalaczniki", "p.pdf", []byte(tinyPDF))
		ids = append(ids, id(up["id"]))
	}
	form := url.Values{"title": {"Wiele plików"}, "category": {"inne"}, "visibility": {"all"}, "body": {"Cztery pliki to za dużo."}, "delay": {"1h"}, "attachment": ids}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusUnprocessableEntity {
		t.Fatalf("four files: %d", code)
	}
	if n := e.count(`SELECT COUNT(*) FROM issues`); n != 0 {
		t.Fatalf("a rejected message left an issue: %d", n)
	}
	form.Set("attachment", ids[0])
	form["attachment"] = ids[:3]
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatalf("three files: %d", code)
	}
	// somebody else's file cannot be attached
	_, mine := tw.marta.upload("/dom/zalaczniki", "m.pdf", []byte(tinyPDF))
	if code, _ := tw.jan.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"Cudzy plik"}, "attachment": {id(mine["id"])}}); code != http.StatusUnprocessableEntity {
		t.Fatalf("foreign file: %d", code)
	}
	// removing an unused file
	if code, _ := tw.marta.post("/dom/zalaczniki/"+id(mine["id"])+"/usun", url.Values{}); code != http.StatusOK {
		t.Fatalf("remove: %d", code)
	}
	if resp, _ := tw.marta.raw(mine["url"].(string)); resp.StatusCode != http.StatusNotFound {
		t.Fatal("removed file is still served")
	}
	// at most ten waiting uploads
	for i := 0; i < store.MaxPendingPerUser; i++ {
		tw.piotr.upload("/dom/zalaczniki", "p.pdf", []byte(tinyPDF))
	}
	if code, out := tw.piotr.upload("/dom/zalaczniki", "p.pdf", []byte(tinyPDF)); code != http.StatusUnprocessableEntity {
		t.Fatalf("eleventh waiting file: %d %v", code, out)
	}
}

func TestAttachmentOnCommentAndNeighbourVisibility(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama", "all", "1h")
	_, up := tw.marta.upload("/dom/zalaczniki", "foto.jpg", photo(t, 20, 20))
	if code, _ := tw.marta.post("/dom/sprawy/1/wpisy", url.Values{"kind": {"comment"}, "body": {"U mnie to samo."}, "attachment": {id(up["id"])}}); code != http.StatusOK {
		t.Fatal(code)
	}
	entries, _ := e.st.Entries(context.Background(), tw.tenant.ID, tw.issue(1).ID, 0)
	if last := entries[len(entries)-1]; len(last.Attachments) != 1 || last.Attachments[0].UploaderID == 0 {
		t.Fatalf("comment attachments: %+v", last.Attachments)
	}
	if resp, _ := tw.piotr.raw(up["url"].(string)); resp.StatusCode != http.StatusOK {
		t.Fatalf("a neighbour cannot see a comment photo: %d", resp.StatusCode)
	}
	// a comment is not sent to the manager: its file stays out of the mail
	for _, m := range e.transport.msgs {
		if bytes.Contains(m, []byte("foto.jpg")) {
			t.Fatal("a comment file was mailed to the manager")
		}
	}
}

func TestManagerAttachmentsAreKeptOrRecordedAsSkipped(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	tw.newIssue(tw.jan, "Brama garażowa", "all", "now")
	e.flush()
	b64 := func(b []byte) string {
		s := base64.StdEncoding.EncodeToString(b)
		var out strings.Builder
		for len(s) > 76 {
			out.WriteString(s[:76] + "\r\n")
			s = s[76:]
		}
		return out.String() + s
	}
	part := func(name, ct string, data []byte) string {
		return "--B\r\nContent-Type: " + ct + "; name=\"" + name + "\"\r\nContent-Disposition: attachment; filename=\"" + name + "\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64(data) + "\r\n"
	}
	raw := "From: Zarządca <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Brama garażowa\r\nMessage-ID: <att1@administrator24.pl>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nWysyłam protokół i zdjęcie.\r\n" +
		part("protokol.pdf", "application/pdf", []byte(tinyPDF)) +
		part("zdjecie.jpg", "image/jpeg", photo(t, 30, 30)) +
		part("makro.docm", "application/vnd.ms-word", macroDocx(t)) +
		part("udaje.jpg", "image/jpeg", []byte("<html>not a jpeg</html>")) +
		part("czwarty.pdf", "application/pdf", []byte(tinyPDF)) +
		part("piaty.pdf", "application/pdf", []byte(tinyPDF)) +
		"--B--\r\n"
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "matched") {
		t.Fatalf("webhook: %d %s", code, out)
	}
	entries, _ := e.st.Entries(context.Background(), tw.tenant.ID, tw.issue(1).ID, 0)
	var reply store.Entry
	for _, en := range entries {
		if en.Kind == "manager_reply" {
			reply = en
		}
	}
	got := map[string]store.Attachment{}
	for _, a := range reply.Attachments {
		got[a.Name] = a
	}
	if len(got) != 6 {
		t.Fatalf("recorded: %+v", reply.Attachments)
	}
	for _, name := range []string{"protokol.pdf", "zdjecie.webp", "czwarty.pdf"} {
		if got[name].State != "attached" || got[name].Origin != "inbound" {
			t.Errorf("%s: %+v", name, got[name])
		}
	}
	for name, why := range map[string]string{"makro.docm": "dokument z makrami lub skryptami", "udaje.jpg": "nieobsługiwany typ", "piaty.pdf": "za dużo plików"} {
		if got[name].State != "skipped" || got[name].SkipReason != why {
			t.Errorf("%s: %+v (want skipped: %s)", name, got[name], why)
		}
	}
	// a neighbour opens the kept file; the metadata of the photo is gone
	resp, body := tw.marta.raw("/dom/zalaczniki/" + strconv.FormatInt(got["zdjecie.webp"].ID, 10))
	if resp.StatusCode != http.StatusOK || bytes.Contains(body, []byte("GPS 52")) {
		t.Fatalf("inbound photo: %d", resp.StatusCode)
	}
	// a skipped file has no content to open
	if resp, _ := tw.marta.raw("/dom/zalaczniki/" + strconv.FormatInt(got["makro.docm"].ID, 10)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("skipped file served: %d", resp.StatusCode)
	}
	// the same mail again changes nothing
	e.webhook("sprawy@domofon.mleczki.pl", raw)
	if n := e.count(`SELECT COUNT(*) FROM attachments`); n != 6 {
		t.Fatalf("duplicate delivery stored more files: %d", n)
	}
}

func TestOrphanFilesAreCleanedAndBackupCoversFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tw := e.town("dom", "zarzadca@administrator24.pl", "", "admin@dom.example.com")
	_, used := tw.jan.upload("/dom/zalaczniki", "a.pdf", []byte(tinyPDF))
	_, stale := tw.jan.upload("/dom/zalaczniki", "b.pdf", []byte(tinyPDF))
	form := url.Values{"title": {"Z plikiem"}, "category": {"inne"}, "visibility": {"all"}, "body": {"Plik jest w załączniku."}, "delay": {"1h"}, "attachment": {id(used["id"])}}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	// a file on disk that no row points to (an upload that died half way), and an old unused upload
	stray := filepath.Join(e.st.FilesDir, "zz", "stray")
	_ = os.MkdirAll(filepath.Dir(stray), 0o750)
	_ = os.WriteFile(stray, []byte("x"), 0o640)
	old := time.Now().Add(-3 * time.Hour)
	_ = os.Chtimes(stray, old, old)
	e.st.Now = func() time.Time { return time.Now().Add(26 * time.Hour) }
	n, err := e.st.CleanupAttachments(ctx)
	e.st.Now = func() time.Time { return time.Now().UTC() }
	if err != nil || n != 2 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
	if resp, _ := tw.jan.raw(stale["url"].(string)); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("stale upload kept: %d", resp.StatusCode)
	}
	if resp, _ := tw.jan.raw(used["url"].(string)); resp.StatusCode != http.StatusOK {
		t.Fatalf("used file removed: %d", resp.StatusCode)
	}
	if _, err := os.Stat(stray); err == nil {
		t.Fatal("stray file kept")
	}
	// backup: files are in the database, so its copy carries them
	dir := t.TempDir()
	dbCopy := filepath.Join(dir, "copy.db")
	if err := e.st.Backup(ctx, dbCopy); err != nil {
		t.Fatal(err)
	}
	restored, err := store.Open(ctx, dbCopy)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	restored.FilesDir = filepath.Join(dir, "nothing")
	a, err := restored.Attachment(ctx, tw.tenant.ID, int64(used["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if data, err := restored.ReadAttachment(a); err != nil || string(data) != tinyPDF {
		t.Fatalf("restored bytes: %v", err)
	}
	if missing, err := restored.MissingFiles(ctx); err != nil || len(missing) != 0 {
		t.Fatalf("missing: %v %v", missing, err)
	}
	// an attachment saved before files moved into the database is still read from the folder and backed up
	legacy := filepath.Join(e.st.FilesDir, "ab", "legacy")
	_ = os.MkdirAll(filepath.Dir(legacy), 0o750)
	_ = os.WriteFile(legacy, []byte(tinyPDF), 0o640)
	jan := mustUser(t, e, "jan@dom.example.com")
	res, err := e.st.DB.Exec(`INSERT INTO attachments (tenant_id, uploader_id, origin, state, name, mime, size, sha256, storage_key, created_at)
		VALUES (?, ?, 'upload', 'pending', 'stary.pdf', 'application/pdf', ?, '', 'ab/legacy', ?)`, tw.tenant.ID, jan.ID, len(tinyPDF), store.Format(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	lid, _ := res.LastInsertId()
	la, _ := e.st.Attachment(ctx, tw.tenant.ID, lid)
	if data, err := e.st.ReadAttachment(la); err != nil || string(data) != tinyPDF {
		t.Fatalf("legacy bytes: %v", err)
	}
	if k, err := e.st.BackupFiles(ctx, filepath.Join(dir, "files")); err != nil || k != 1 {
		t.Fatalf("backup of legacy files: %d %v", k, err)
	}
}

func macroDocx(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range [][2]string{{"[Content_Types].xml", "<Types/>"}, {"word/document.xml", "<w/>"}, {"word/vbaProject.bin", "\x00"}} {
		w, _ := zw.Create(f[0])
		_, _ = w.Write([]byte(f[1]))
	}
	_ = zw.Close()
	return b.Bytes()
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.st.DB.QueryRow(query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func officeZip(t *testing.T, parts ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range parts {
		w, _ := zw.Create(f[0])
		_, _ = w.Write([]byte(f[1]))
	}
	_ = zw.Close()
	return b.Bytes()
}

func TestOfficeDocumentsGoToTheManagerAndComeBack(t *testing.T) {
	e := newEnv(t)
	tw := e.town("dom", "zarzadca@administrator24.pl", "administrator24.pl", "admin@dom.example.com")
	docx := officeZip(t, [2]string{"[Content_Types].xml", "<Types/>"}, [2]string{"word/document.xml", "<w:document/>"})
	code, up := tw.jan.upload("/dom/zalaczniki", "Wniosek o naprawę.docx", docx)
	if code != http.StatusCreated || up["mime"] != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" || up["image"] != false {
		t.Fatalf("docx: %d %v", code, up)
	}
	if code, out := tw.jan.upload("/dom/zalaczniki", "makro.docm", macroDocx(t)); code != http.StatusUnprocessableEntity || !strings.Contains(fmt.Sprint(out["error"]), "makra") {
		t.Fatalf("macro: %d %v", code, out)
	}
	if code, out := tw.jan.upload("/dom/zalaczniki", "stary.doc", []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1....")); code != http.StatusUnprocessableEntity || !strings.Contains(fmt.Sprint(out["error"]), "DOCX") {
		t.Fatalf("legacy: %d %v", code, out)
	}
	_, txt := tw.jan.upload("/dom/zalaczniki", "odczyty.csv", []byte("lokal;woda\n12;3,5\n"))
	form := url.Values{"title": {"Wniosek"}, "category": {"inne"}, "visibility": {"all"}, "body": {"W załączniku wniosek i odczyty."}, "delay": {"now"},
		"attachment": {id(up["id"]), id(txt["id"])}}
	if code, _ := tw.jan.post("/dom/sprawy/nowa", form); code != http.StatusOK {
		t.Fatal(code)
	}
	e.flush()
	var msg string
	for _, m := range e.transport.msgs {
		if strings.Contains(string(m), "administrator24") {
			msg = string(m)
		}
	}
	if !strings.Contains(msg, "wordprocessingml.document") || !strings.Contains(msg, "text/csv") {
		t.Fatal("the documents did not go to the manager")
	}
	resp, _ := tw.marta.raw(txt["url"].(string))
	if resp.Header.Get("Content-Type") != "text/csv; charset=utf-8" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("csv download: %v", resp.Header)
	}
	// the manager answers with a spreadsheet
	xlsx := officeZip(t, [2]string{"[Content_Types].xml", "<Types/>"}, [2]string{"xl/workbook.xml", "<workbook/>"})
	b64 := base64.StdEncoding.EncodeToString(xlsx)
	raw := "From: Zarządca <zarzadca@administrator24.pl>\r\nSubject: Re: [Dom #1] Wniosek\r\nMessage-ID: <x1@administrator24.pl>\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nW załączniku zestawienie.\r\n" +
		"--B\r\nContent-Type: application/octet-stream; name=\"zestawienie.xlsx\"\r\nContent-Disposition: attachment; filename=\"zestawienie.xlsx\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" + b64 + "\r\n--B--\r\n"
	if code, out := e.webhook("sprawy@domofon.mleczki.pl", raw); code != http.StatusOK || !strings.Contains(out, "matched") {
		t.Fatalf("webhook: %d %s", code, out)
	}
	if n := e.count(`SELECT COUNT(*) FROM attachments WHERE origin = 'inbound' AND state = 'attached' AND name = 'zestawienie.xlsx' AND data IS NOT NULL`); n != 1 {
		t.Fatalf("manager's spreadsheet not kept: %d", n)
	}
	if _, page := tw.marta.get("/dom/sprawy/1"); !strings.Contains(page, "zestawienie.xlsx") {
		t.Fatal("the spreadsheet is not on the issue page")
	}
}
