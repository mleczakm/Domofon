package theme

import (
	"bytes"
	"encoding/binary"
	"github.com/gen2brain/webp"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

// building is a synthetic photo: blue sky above a red-brick wall, with a small green door.
func building(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{120, 170, 225, 255}
			if y > h/3 {
				c = color.RGBA{170, 70, 50, 255}
			}
			if y > h*3/4 && x > w/2 && x < w/2+w/12 {
				c = color.RGBA{30, 120, 60, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func TestPaletteFromAPhotoKeepsTextReadable(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, building(800, 600)); err != nil {
		t.Fatal(err)
	}
	cover, err := Process(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(cover.Seeds) < 2 {
		t.Fatalf("seeds: %+v", cover.Seeds)
	}
	first, _ := parseHex(cover.Seeds[0].Hex)
	if first.H > 60 && first.H < 330 { // brick red (hue about 30) beats the bigger but calmer sky
		t.Fatalf("first seed should be the brick: %+v", cover.Seeds)
	}
	for _, s := range append(cover.Seeds, Seed{Hex: "#808080"}, Seed{Hex: "#ffff00"}, Seed{Hex: "#000000"}, Seed{Hex: "#0000ff"}) {
		tok, ok := Build(s.Hex)
		if !ok {
			t.Fatal(s)
		}
		b, _ := parseHex(tok.Light["--brand"])
		if c := contrast(white, b); c < 4.5 {
			t.Errorf("%s: white on brand %.2f", s.Hex, c)
		}
		bg, _ := parseHex(tok.Light["--bg"])
		if c := contrast(bg, b); c < 4.2 {
			t.Errorf("%s: brand on background %.2f", s.Hex, c)
		}
		db, _ := parseHex(tok.Dark["--brand"])
		if c := contrast(db, darkOnBrand); c < 4.5 {
			t.Errorf("%s: dark text on dark brand %.2f", s.Hex, c)
		}
		dbg, _ := parseHex(tok.Dark["--bg"])
		if c := contrast(db, dbg); c < 4.5 {
			t.Errorf("%s: dark brand on dark background %.2f", s.Hex, c)
		}
		css := tok.CSS()
		if strings.ContainsAny(css, "<>\"'\\") || !strings.Contains(css, "--brand:#") {
			t.Errorf("css: %s", css)
		}
	}
	// the cover is re-encoded and scaled down
	large, err := webp.DecodeConfig(bytes.NewReader(cover.Large))
	if err != nil || large.Width != 800 {
		t.Fatalf("large: %+v %v", large, err)
	}
	small, _ := webp.DecodeConfig(bytes.NewReader(cover.Small))
	if small.Width != SmallSide || small.Height != 540 {
		t.Fatalf("small: %+v", small)
	}
}

func TestCoverRejectsWhatIsNotAPhoto(t *testing.T) {
	if _, err := Process([]byte("<svg/>")); err != ErrFormat {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, building(200, 100))
	if _, err := Process(buf.Bytes()); err != ErrSmall {
		t.Fatal(err)
	}
}

// withOrientation puts an EXIF block with the given orientation right after the JPEG start marker.
func withOrientation(jpg []byte, o uint16) []byte {
	tiff := []byte("MM\x00\x2a\x00\x00\x00\x08\x00\x01")
	entry := make([]byte, 12)
	binary.BigEndian.PutUint16(entry, 0x0112)
	binary.BigEndian.PutUint16(entry[2:], 3)
	binary.BigEndian.PutUint32(entry[4:], 1)
	binary.BigEndian.PutUint16(entry[8:], o)
	tiff = append(append(tiff, entry...), 0, 0, 0, 0)
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	out = append(out, payload...)
	return append(out, jpg[2:]...)
}

func TestPhoneOrientationIsApplied(t *testing.T) {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, building(800, 400), nil)
	cover, err := Process(withOrientation(buf.Bytes(), 6))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := webp.DecodeConfig(bytes.NewReader(cover.Large))
	if cfg.Width != 400 || cfg.Height != 800 {
		t.Fatalf("rotated: %dx%d", cfg.Width, cfg.Height)
	}
	// the metadata is gone: no EXIF block in the stored file
	if bytes.Contains(cover.Large, []byte("Exif")) {
		t.Fatal("EXIF kept")
	}
}

func TestSettingsSurviveBrokenJSON(t *testing.T) {
	if s := ParseSettings("{oops"); len(s.Seeds) != 0 {
		t.Fatal(s)
	}
	s := ParseSettings(`{"seeds":[{"hex":"#aa3322"}],"pick":7}`)
	if seed, ok := s.Seed(); !ok || seed.Hex != "#aa3322" {
		t.Fatal(s)
	}
}
