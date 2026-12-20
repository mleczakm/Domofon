package imgenc

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/gen2brain/webp"
)

func TestWebPIsSmallAndReadable(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1200))
	for y := 0; y < 1200; y++ {
		for x := 0; x < 1600; x++ {
			img.Set(x, y, color.RGBA{uint8(x / 7), uint8(y / 5), 120, 255})
		}
	}
	small := Fit(img, 800, 800)
	if small.Bounds().Dx() != 800 || small.Bounds().Dy() != 600 {
		t.Fatal(small.Bounds())
	}
	data, err := WebP(small, 80)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		t.Fatalf("not WebP: % x", data[:16])
	}
	back, err := webp.Decode(bytes.NewReader(data))
	if err != nil || back.Bounds().Dx() != 800 {
		t.Fatalf("decode: %v", err)
	}
	if Fit(img, 4000, 4000).Bounds().Dx() != 1600 {
		t.Fatal("must not scale up")
	}
}
