// Package files checks and cleans attachments. Accepted are photos (JPEG, PNG, WebP), PDF, office documents
// without macros (DOCX, XLSX, PPTX, ODT, ODS, ODP) and plain text or CSV. The type comes from the content
// (never from the name the sender gave). Photos are decoded, scaled down and written again as WebP, so that
// metadata (EXIF with location, camera, author) does not travel; oversized images are refused before
// they are decoded.
package files

import (
	"archive/zip"
	"bytes"
	"errors"
	"image"
	_ "image/jpeg" // decoders of accepted photos
	_ "image/png"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gen2brain/webp"
	"github.com/mleczakm/domofon/internal/imgenc"
)

// Limits of attachments.
const (
	MaxFiles     = 3        // per message
	MaxFileSize  = 5 << 20  // one file after cleaning
	MaxTotalSize = 10 << 20 // all files of a message
	MaxUpload    = 12 << 20 // the largest body read from an upload, before cleaning
	MaxPixels    = 24 << 20 // width × height of an image that is decoded
	MaxSide      = 12000
	// PhotoSide is the longest side of a stored photo: sharp on any phone and on a laptop screen.
	PhotoSide = 2048
	photoQ    = 82
)

// Reasons a file is refused. The text is shown to the person.
var (
	ErrType     = errors.New("Dozwolone są zdjęcia (JPEG, PNG, WebP), PDF, dokumenty Word, Excel, PowerPoint i OpenDocument (bez makr) oraz pliki tekstowe i CSV.")
	ErrMacro    = errors.New("Dokument zawiera makra lub aktywne elementy. Zapisz go jako zwykły plik (np. DOCX, XLSX) albo PDF.")
	ErrLegacy   = errors.New("Starych formatów DOC, XLS, PPT i RTF nie przyjmujemy. Zapisz plik jako DOCX, XLSX, PPTX albo PDF.")
	ErrTooBig   = errors.New("Plik jest za duży (najwyżej 5 MB).")
	ErrPixels   = errors.New("Obraz ma zbyt dużo pikseli, zmniejsz go i spróbuj ponownie.")
	ErrBroken   = errors.New("Nie udało się odczytać pliku. Jest uszkodzony albo nie jest tym, za co się podaje.")
	ErrActive   = errors.New("Plik PDF zawiera skrypty lub osadzone pliki. Zapisz go ponownie bez nich.")
	ErrEmptyUse = errors.New("Plik jest pusty.")
)

// Clean is a file that passed the checks.
type Clean struct {
	Data []byte
	MIME string
	Name string // safe display name with the extension of the real type
}

// Office and text types.
const (
	DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	PPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	ODT  = "application/vnd.oasis.opendocument.text"
	ODS  = "application/vnd.oasis.opendocument.spreadsheet"
	ODP  = "application/vnd.oasis.opendocument.presentation"
	TXT  = "text/plain"
	CSV  = "text/csv"
)

var exts = map[string]string{
	"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "application/pdf": ".pdf",
	DOCX: ".docx", XLSX: ".xlsx", PPTX: ".pptx", ODT: ".odt", ODS: ".ods", ODP: ".odp", TXT: ".txt", CSV: ".csv",
}

// Ext is the file extension of an accepted type.
func Ext(mime string) string { return exts[mime] }

// Allowed reports whether a type may be attached.
func Allowed(mime string) bool { return Ext(mime) != "" }

// IsImage reports whether a stored type is a photo that a page may show.
func IsImage(mime string) bool {
	return mime == "image/webp" || mime == "image/jpeg" || mime == "image/png"
}

// Sniff returns the type of the content, or "" when it is not an accepted one. The name only tells text
// from CSV; it never decides whether a file is accepted.
func Sniff(data []byte) string { t, _ := sniff("", data); return t }

func sniff(name string, data []byte) (string, error) {
	switch {
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", nil
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", nil
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp", nil
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf", nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return sniffZip(data)
	case bytes.HasPrefix(data, []byte("\xD0\xCF\x11\xE0\xA1\xB1\x1A\xE1")), bytes.HasPrefix(data, []byte("{\\rtf")):
		return "", ErrLegacy
	}
	// text only under its own name: a "photo.jpg" or "script.js" made of text is not a text document
	switch ext := strings.ToLower(filepath.Ext(name)); {
	case !isText(data):
	case ext == ".csv":
		return CSV, nil
	case ext == ".txt" || ext == "":
		return TXT, nil
	}
	return "", ErrType
}

// isText accepts UTF-8 (or plain ASCII) without control characters other than tabs and line breaks.
func isText(data []byte) bool {
	data = bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))
	if !utf8.Valid(data) {
		return false
	}
	for _, r := range string(data) {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0x7F {
			return false
		}
	}
	return true
}

var macroPart = regexp.MustCompile(`(?i)(vbaProject\.bin|vbaData\.xml|/activeX/|^Basic/|^Scripts/|\.bin$)`)

// sniffZip tells an office document from any other ZIP and refuses documents with macros, ActiveX controls
// or embedded binary objects. It also guards against archives that unpack to far more than they weigh.
func sniffZip(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrBroken
	}
	if len(zr.File) > 5000 {
		return "", ErrBroken
	}
	var unpacked uint64
	names := map[string]*zip.File{}
	for _, f := range zr.File {
		unpacked += f.UncompressedSize64
		names[f.Name] = f
		if macroPart.MatchString(f.Name) {
			return "", ErrMacro
		}
	}
	if unpacked > 200<<20 {
		return "", ErrBroken
	}
	read := func(name string, limit int64) string {
		f := names[name]
		if f == nil {
			return ""
		}
		rc, err := f.Open()
		if err != nil {
			return ""
		}
		defer rc.Close()
		b, _ := io.ReadAll(io.LimitReader(rc, limit))
		return string(b)
	}
	if ct := read("[Content_Types].xml", 1<<20); ct != "" {
		if strings.Contains(strings.ToLower(ct), "macroenabled") || strings.Contains(ct, "vbaProject") {
			return "", ErrMacro
		}
		switch {
		case names["word/document.xml"] != nil:
			return DOCX, nil
		case names["xl/workbook.xml"] != nil:
			return XLSX, nil
		case names["ppt/presentation.xml"] != nil:
			return PPTX, nil
		}
		return "", ErrType
	}
	switch strings.TrimSpace(read("mimetype", 200)) {
	case ODT:
		return ODT, nil
	case ODS:
		return ODS, nil
	case ODP:
		return ODP, nil
	}
	return "", ErrType
}

// SafeName keeps a readable file name: no path, no control or bidi characters, at most 80 characters, and
// the extension of the real type.
func SafeName(name, mime string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	return cleanName(strings.TrimSuffix(name, filepath.Ext(name))) + Ext(mime)
}

// DisplayName cleans the name of a file that is not kept, leaving its extension as the sender wrote it.
func DisplayName(name string) string {
	n := cleanName(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	if r := []rune(n); len(r) > 100 {
		n = string(r[:100])
	}
	return n
}

func cleanName(base string) string {
	var b strings.Builder
	for _, r := range base {
		switch {
		case unicode.IsControl(r), r == '‮', r == '‭', r == '‎', r == '‏', r == '"', r == '<', r == '>', r == ':', r == '|', r == '?', r == '*':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	base = strings.TrimSpace(strings.Trim(b.String(), "."))
	if r := []rune(base); len(r) > 80 {
		base = string(r[:80])
	}
	if base == "" || base == "." || base == ".." {
		base = "zalacznik"
	}
	return base
}

var activePDF = regexp.MustCompile(`/(JavaScript|JS|Launch|EmbeddedFile|RichMedia)\b`)

// Sanitize checks a file and returns the version that is stored and sent on.
func Sanitize(name string, data []byte) (Clean, error) {
	if len(data) == 0 {
		return Clean{}, ErrEmptyUse
	}
	mime, err := sniff(name, data)
	if err != nil {
		return Clean{}, err
	}
	if !IsImage(mime) {
		if len(data) > MaxFileSize {
			return Clean{}, ErrTooBig
		}
		if mime == "application/pdf" {
			if !bytes.Contains(data, []byte("%%EOF")) || !bytes.Contains(data, []byte("obj")) {
				return Clean{}, ErrBroken
			}
			if activePDF.Match(data) {
				return Clean{}, ErrActive
			}
		}
		return Clean{Data: data, MIME: mime, Name: SafeName(name, mime)}, nil
	}
	var cfg image.Config
	if mime == "image/webp" {
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	} else {
		var format string
		cfg, format, err = image.DecodeConfig(bytes.NewReader(data))
		if err == nil && (format == "jpeg") != (mime == "image/jpeg") {
			err = ErrBroken
		}
	}
	if err != nil {
		return Clean{}, ErrBroken
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSide || cfg.Height > MaxSide || cfg.Width*cfg.Height > MaxPixels {
		return Clean{}, ErrPixels
	}
	orient := 1
	if mime == "image/jpeg" {
		orient = jpegOrientation(data)
	}
	var img image.Image
	if mime == "image/webp" {
		img, err = webp.Decode(bytes.NewReader(data))
	} else {
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return Clean{}, ErrBroken
	}
	img = orientate(imgenc.Fit(img, PhotoSide, PhotoSide), orient)
	const out = "image/webp"
	for attempt := 0; attempt < 4; attempt++ {
		enc, err := imgenc.WebP(img, photoQ)
		if err != nil {
			return Clean{}, ErrBroken
		}
		if len(enc) <= MaxFileSize {
			return Clean{Data: enc, MIME: out, Name: SafeName(name, out)}, nil
		}
		img = halve(img) // still too heavy: half the size on each side and try again
	}
	return Clean{}, ErrTooBig
}

// jpegOrientation reads the EXIF orientation (1–8); 1 when there is none or it cannot be read.
func jpegOrientation(data []byte) int {
	i := 2
	for i+4 <= len(data) {
		if data[i] != 0xFF {
			return 1
		}
		marker := data[i+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan: no more headers
			return 1
		}
		size := int(data[i+2])<<8 | int(data[i+3])
		if size < 2 || i+2+size > len(data) {
			return 1
		}
		seg := data[i+4 : i+2+size]
		if marker == 0xE1 && bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var u16 func([]byte) int
	var u32 func([]byte) int
	switch string(t[:2]) {
	case "II":
		u16 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 }
		u32 = func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24 }
	case "MM":
		u16 = func(b []byte) int { return int(b[0])<<8 | int(b[1]) }
		u32 = func(b []byte) int { return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3]) }
	default:
		return 1
	}
	off := u32(t[4:8])
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := u16(t[off : off+2])
	for k := 0; k < n && off+2+12*(k+1) <= len(t); k++ {
		e := t[off+2+12*k : off+2+12*(k+1)]
		if u16(e[:2]) == 0x0112 {
			if v := u16(e[8:10]); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orientate applies the EXIF orientation so the picture looks right once the tag is gone.
func orientate(src image.Image, o int) image.Image {
	if o <= 1 || o > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	nw, nh := w, h
	if o >= 5 {
		nw, nh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// halve shrinks an image to half the size by averaging 2×2 blocks.
func halve(src image.Image) image.Image {
	b := src.Bounds()
	w, h := b.Dx()/2, b.Dy()/2
	if w < 1 || h < 1 {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl, a uint32
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					cr, cg, cb, ca := src.At(b.Min.X+2*x+dx, b.Min.Y+2*y+dy).RGBA()
					r, g, bl, a = r+cr, g+cg, bl+cb, a+ca
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = byte(r/4>>8), byte(g/4>>8), byte(bl/4>>8), byte(a/4>>8)
		}
	}
	return dst
}
