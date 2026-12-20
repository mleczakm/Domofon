package files

import (
	"archive/zip"
	"bytes"
	"github.com/gen2brain/webp"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
)

func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 128, 255})
		}
	}
	return img
}

// jpegWithEXIF builds a JPEG with an EXIF block that has an orientation and a made-up GPS marker.
func jpegWithEXIF(t *testing.T, w, h, orientation int) []byte {
	t.Helper()
	var plain bytes.Buffer
	if err := jpeg.Encode(&plain, testImage(w, h), nil); err != nil {
		t.Fatal(err)
	}
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, byte(orientation), 0, 0, 0, 0, 0, 0}
	tiff = append(tiff, []byte("GPSLatitude=52.2297N secret-camera-serial")...)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	n := len(seg) + 2
	out := []byte{0xFF, 0xD8, 0xFF, 0xE1, byte(n >> 8), byte(n)}
	out = append(out, seg...)
	return append(out, plain.Bytes()[2:]...)
}

func TestJPEGMetadataIsRemovedAndOrientationApplied(t *testing.T) {
	in := jpegWithEXIF(t, 40, 20, 6) // rotate 90° clockwise to display
	if !bytes.Contains(in, []byte("GPSLatitude")) || jpegOrientation(in) != 6 {
		t.Fatal("test file is not what the test needs")
	}
	c, err := Sanitize("IMG_0001.JPG", in)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(c.Data, []byte("GPSLatitude")) || bytes.Contains(c.Data, []byte("Exif")) || bytes.Contains(c.Data, []byte("secret-camera")) {
		t.Fatal("metadata survived")
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil || cfg.Width != 20 || cfg.Height != 40 {
		t.Fatalf("orientation not applied: %+v %v", cfg, err)
	}
	if c.MIME != "image/webp" || c.Name != "IMG_0001.webp" {
		t.Fatalf("%+v", c)
	}
}

func TestAllOrientationsGiveTheRightShape(t *testing.T) {
	for o := 1; o <= 8; o++ {
		c, err := Sanitize("a.jpg", jpegWithEXIF(t, 30, 10, o))
		if err != nil {
			t.Fatal(o, err)
		}
		cfg, _ := webp.DecodeConfig(bytes.NewReader(c.Data))
		wantW, wantH := 30, 10
		if o >= 5 {
			wantW, wantH = 10, 30
		}
		if cfg.Width != wantW || cfg.Height != wantH {
			t.Errorf("orientation %d: %dx%d", o, cfg.Width, cfg.Height)
		}
	}
}

func TestPNGIsReencodedWithoutChunks(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, testImage(30, 30))
	raw := b.Bytes()
	// add a text chunk before IEND
	data := []byte("tEXtAuthor\x00Marta")
	chunk := append([]byte{0, 0, 0, byte(len(data) - 4)}, data...)
	crc := crc32.ChecksumIEEE(data)
	chunk = append(chunk, byte(crc>>24), byte(crc>>16), byte(crc>>8), byte(crc))
	raw = append(raw[:len(raw)-12], append(chunk, raw[len(raw)-12:]...)...)
	c, err := Sanitize("zdjecie.png", raw)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if bytes.Contains(c.Data, []byte("tEXt")) {
		t.Fatal("text chunk survived")
	}
}

func TestTypeComesFromContentNotName(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, testImage(10, 10))
	c, err := Sanitize("../../etc/passwd.pdf", b.Bytes())
	if err != nil || c.MIME != "image/webp" || c.Name != "passwd.webp" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, in := range [][]byte{[]byte("GIF89a\x01\x00\x01\x00\x80\x00\x00"), []byte("MZ\x90\x00"), []byte("\x7fELF\x02\x01")} {
		if _, err := Sanitize("x.jpg", in); err != ErrType {
			t.Fatalf("%q: %v", in[:4], err)
		}
	}
	// text is accepted only as .txt or .csv: markup or a script under another name is refused
	for _, name := range []string{"x.html", "x.js", "x.jpg", "x.svg"} {
		if _, err := Sanitize(name, []byte("<html><script>alert(1)</script>")); err != ErrType {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if c, err := Sanitize("notatka.txt", []byte("<b>to tylko tekst</b>")); err != nil || c.MIME != TXT {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := Sanitize("x.docx", []byte("PK\x03\x04")); err != ErrBroken {
		t.Fatal(err)
	}
	if _, err := Sanitize("x.jpg", nil); err != ErrEmptyUse {
		t.Fatal(err)
	}
	// a JPEG header followed by rubbish
	if _, err := Sanitize("x.jpg", append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("rubbish")...)); err != ErrBroken {
		t.Fatal(err)
	}
}

func TestDecompressionBombIsRefusedBeforeDecoding(t *testing.T) {
	// a valid PNG header that claims 30000×30000 pixels, with no pixel data
	img := image.NewGray(image.Rect(0, 0, 1, 1))
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	raw := b.Bytes()
	raw[16], raw[17], raw[18], raw[19] = 0, 0, 0x75, 0x30 // width 30000
	raw[20], raw[21], raw[22], raw[23] = 0, 0, 0x75, 0x30 // height 30000
	if _, err := Sanitize("bomb.png", raw); err != ErrPixels && err != ErrBroken {
		t.Fatalf("bomb: %v", err)
	}
	if _, err := Sanitize("bomb.png", raw); err == nil {
		t.Fatal("bomb accepted")
	}
	// 5200×5000 = 26M pixels: over the limit, refused without decoding
	var big bytes.Buffer
	_ = png.Encode(&big, image.NewGray(image.Rect(0, 0, 5200, 5000)))
	if _, err := Sanitize("big.png", big.Bytes()); err != ErrPixels {
		t.Fatalf("25M pixels: %v", err)
	}
}

func TestPDF(t *testing.T) {
	ok := "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< >>\n%%EOF\n"
	c, err := Sanitize("Protokół z przeglądu.pdf", []byte(ok))
	if err != nil || c.MIME != "application/pdf" || c.Name != "Protokół z przeglądu.pdf" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []string{
		strings.Replace(ok, "<< /Type /Catalog >>", "<< /OpenAction << /S /JavaScript /JS (app.alert(1)) >> >>", 1),
		strings.Replace(ok, "<< /Type /Catalog >>", "<< /Type /EmbeddedFile >>", 1),
	} {
		if _, err := Sanitize("x.pdf", []byte(bad)); err != ErrActive {
			t.Fatalf("active content accepted: %v", err)
		}
	}
	if _, err := Sanitize("x.pdf", []byte("%PDF-1.4 truncated")); err != ErrBroken {
		t.Fatalf("truncated: %v", err)
	}
	if _, err := Sanitize("x.pdf", append([]byte(ok), make([]byte, MaxFileSize)...)); err != ErrTooBig {
		t.Fatalf("big pdf: %v", err)
	}
}

func TestNamesAreSafe(t *testing.T) {
	for in, want := range map[string]string{
		"../../x.jpg":                     "x.jpg",
		"C:\\Users\\jan\\zdjęcie.jpg":     "zdjęcie.jpg",
		"a\u202eb.jpg":                    "a_b.jpg",
		"":                                "zalacznik.jpg",
		"...jpg":                          "zalacznik.jpg",
		"na\x00me.jpg":                    "na_me.jpg",
		strings.Repeat("ż", 300) + ".jpg": strings.Repeat("ż", 80) + ".jpg",
	} {
		if got := SafeName(in, "image/jpeg"); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	if got := DisplayName("../faktura.xlsx"); got != "faktura.xlsx" {
		t.Errorf("display: %q", got)
	}
}

// zipOf builds a ZIP with the given files (the first one stored as written, like ODF's mimetype).
func zipOf(t *testing.T, files ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range files {
		w, err := zw.Create(f[0])
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f[1]))
	}
	_ = zw.Close()
	return b.Bytes()
}

func TestOfficeDocumentsWithoutMacrosAreAccepted(t *testing.T) {
	ct := [2]string{"[Content_Types].xml", `<Types><Default Extension="xml" ContentType="application/xml"/></Types>`}
	cases := []struct {
		name string
		data []byte
		mime string
		err  error
	}{
		{"Protokół.docx", zipOf(t, ct, [2]string{"word/document.xml", "<w:document/>"}), DOCX, nil},
		{"koszty.xlsx", zipOf(t, ct, [2]string{"xl/workbook.xml", "<workbook/>"}), XLSX, nil},
		{"zebranie.pptx", zipOf(t, ct, [2]string{"ppt/presentation.xml", "<p/>"}), PPTX, nil},
		{"uchwała.odt", zipOf(t, [2]string{"mimetype", ODT}, [2]string{"content.xml", "<office/>"}), ODT, nil},
		{"plan.ods", zipOf(t, [2]string{"mimetype", ODS}, [2]string{"content.xml", "<office/>"}), ODS, nil},
		{"pokaz.odp", zipOf(t, [2]string{"mimetype", ODP}), ODP, nil},
		{"lista.csv", []byte("lokal;kwota\n12;350,00\n"), CSV, nil},
		{"notatka", []byte("Zażółć gęślą jaźń.\r\n"), TXT, nil},
		{"makro.docm", zipOf(t, ct, [2]string{"word/document.xml", "<w/>"}, [2]string{"word/vbaProject.bin", "\x00"}), "", ErrMacro},
		{"makro.xlsx", zipOf(t, [2]string{"[Content_Types].xml", `<Override ContentType="application/vnd.ms-excel.sheet.macroEnabled.main+xml"/>`}, [2]string{"xl/workbook.xml", "<w/>"}), "", ErrMacro},
		{"kontrolka.docx", zipOf(t, ct, [2]string{"word/document.xml", "<w/>"}, [2]string{"word/activeX/activeX1.xml", "<a/>"}), "", ErrMacro},
		{"osadzony.docx", zipOf(t, ct, [2]string{"word/document.xml", "<w/>"}, [2]string{"word/embeddings/oleObject1.bin", "\x00"}), "", ErrMacro},
		{"basic.odt", zipOf(t, [2]string{"mimetype", ODT}, [2]string{"Basic/Standard/Module1.xml", "<m/>"}), "", ErrMacro},
		{"archiwum.zip", zipOf(t, [2]string{"a.txt", "a"}), "", ErrType},
		{"stary.doc", []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1rest"), "", ErrLegacy},
		{"tekst.rtf", []byte(`{\rtf1\ansi hello}`), "", ErrLegacy},
	}
	for _, c := range cases {
		got, err := Sanitize(c.name, c.data)
		if err != c.err || got.MIME != c.mime {
			t.Errorf("%s: %q %v", c.name, got.MIME, err)
			continue
		}
		if err == nil && (!bytes.Equal(got.Data, c.data) || filepath.Ext(got.Name) != Ext(c.mime)) {
			t.Errorf("%s: stored as %s", c.name, got.Name)
		}
	}
}

func TestWebPPhotosAreScaledDown(t *testing.T) {
	var b bytes.Buffer
	_ = png.Encode(&b, testImage(3000, 1500))
	c, err := Sanitize("panorama.png", b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(c.Data))
	if err != nil || cfg.Width != PhotoSide || cfg.Height != PhotoSide/2 {
		t.Fatalf("%+v %v", cfg, err)
	}
	// a WebP from a phone is accepted and written again
	again, err := Sanitize("z telefonu.webp", c.Data)
	if err != nil || again.MIME != "image/webp" {
		t.Fatalf("%+v %v", again.MIME, err)
	}
}
