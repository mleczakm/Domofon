// Package imgenc scales pictures down and writes them as WebP: smaller files for the same quality, and
// nothing of the original file (EXIF with location, camera, author) is carried over.
package imgenc

import (
	"bytes"
	"image"

	"github.com/gen2brain/webp"
)

// WebP encodes a picture with lossy compression (quality 0..100). Method 1 is about four times faster than
// the default 4 and gives files only a few per cent larger: an upload stays well under a second.
func WebP(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, webp.Options{Quality: quality, Method: 1}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Fit scales a picture down (never up) so that it fits in maxW×maxH, averaging the pixels it covers.
func Fit(src image.Image, maxW, maxH int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h := sw, sh
	if w > maxW || h > maxH {
		if sw*maxH > sh*maxW {
			w, h = maxW, max(1, sh*maxW/sw)
		} else {
			w, h = max(1, sw*maxH/sh), maxH
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	sums := make([]uint64, w*h*3)
	counts := make([]uint32, w*h)
	at := pixelReader(src)
	for y := 0; y < sh; y++ {
		dy := y * h / sh
		for x := 0; x < sw; x++ {
			r, g, bb := at(b.Min.X+x, b.Min.Y+y)
			i := dy*w + x*w/sw
			sums[i*3] += uint64(r)
			sums[i*3+1] += uint64(g)
			sums[i*3+2] += uint64(bb)
			counts[i]++
		}
	}
	for i, n := range counts {
		if n == 0 {
			continue
		}
		o := i * 4
		dst.Pix[o] = uint8(sums[i*3] / uint64(n))
		dst.Pix[o+1] = uint8(sums[i*3+1] / uint64(n))
		dst.Pix[o+2] = uint8(sums[i*3+2] / uint64(n))
		dst.Pix[o+3] = 255
	}
	return dst
}

// pixelReader gives fast access to 8-bit RGB of the common decoded image types; transparency becomes white.
func pixelReader(src image.Image) func(x, y int) (uint8, uint8, uint8) {
	switch m := src.(type) {
	case *image.YCbCr:
		return func(x, y int) (uint8, uint8, uint8) {
			yi, ci := m.YOffset(x, y), m.COffset(x, y)
			return ycc(m.Y[yi], m.Cb[ci], m.Cr[ci])
		}
	case *image.RGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := m.PixOffset(x, y)
			a := uint32(m.Pix[i+3]) // premultiplied
			mix := func(v uint8) uint8 { return uint8(min(255, uint32(v)+255-a)) }
			return mix(m.Pix[i]), mix(m.Pix[i+1]), mix(m.Pix[i+2])
		}
	case *image.NRGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := m.PixOffset(x, y)
			a := uint32(m.Pix[i+3])
			mix := func(v uint8) uint8 { return uint8((uint32(v)*a + 255*(255-a)) / 255) }
			return mix(m.Pix[i]), mix(m.Pix[i+1]), mix(m.Pix[i+2])
		}
	case *image.Gray:
		return func(x, y int) (uint8, uint8, uint8) {
			v := m.Pix[m.PixOffset(x, y)]
			return v, v, v
		}
	}
	return func(x, y int) (uint8, uint8, uint8) {
		r, g, b, a := src.At(x, y).RGBA()
		mix := func(v uint32) uint8 { return uint8((v + (0xffff - a)) >> 8) }
		return mix(r), mix(g), mix(b)
	}
}

func ycc(y, cb, cr uint8) (uint8, uint8, uint8) {
	yy := int32(y) * 0x10101
	cb1, cr1 := int32(cb)-128, int32(cr)-128
	clip := func(v int32) uint8 {
		if uint32(v)&0xff000000 == 0 {
			return uint8(v >> 16)
		}
		if v < 0 {
			return 0
		}
		return 255
	}
	return clip(yy + 91881*cr1), clip(yy - 22554*cb1 - 46802*cr1), clip(yy + 116130*cb1)
}
