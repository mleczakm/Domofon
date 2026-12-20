package theme

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	_ "image/png" // PNG photos are accepted too
)

// Limits of an uploaded cover photo.
const (
	MaxUploadBytes = 15 << 20
	maxPixels      = 60_000_000
	minSide        = 320
	LargeSide      = 2000
	SmallSide      = 720
)

// Errors shown to the administrator.
var (
	ErrFormat = errors.New("Zdjęcie musi być w formacie JPEG albo PNG.")
	ErrSize   = errors.New("Zdjęcie jest za duże: najwyżej 15 MB i 60 megapikseli.")
	ErrSmall  = errors.New("Zdjęcie jest za małe: krótszy bok musi mieć co najmniej 320 pikseli.")
)

// Cover is a processed photo: two JPEG sizes without any metadata (no location, no camera data) and the
// colours found in it.
type Cover struct {
	Large, Small []byte
	Seeds        []Seed
}

// Process checks, straightens, scales down and re-encodes a photo and finds its palette.
func Process(data []byte) (Cover, error) {
	if len(data) > MaxUploadBytes {
		return Cover{}, ErrSize
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" && format != "png" {
		return Cover{}, ErrFormat
	}
	if cfg.Width*cfg.Height > maxPixels {
		return Cover{}, ErrSize
	}
	if min(cfg.Width, cfg.Height) < minSide {
		return Cover{}, ErrSmall
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return Cover{}, ErrFormat
	}
	orientation := 1
	if format == "jpeg" {
		orientation = exifOrientation(data)
	}
	large := orient(resize(img, LargeSide, LargeSide), orientation)
	small := orient(resize(large, SmallSide, SmallSide), 1)
	var out Cover
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, large, &jpeg.Options{Quality: 82}); err != nil {
		return Cover{}, err
	}
	out.Large = append([]byte(nil), buf.Bytes()...)
	buf.Reset()
	if err := jpeg.Encode(&buf, small, &jpeg.Options{Quality: 78}); err != nil {
		return Cover{}, err
	}
	out.Small = append([]byte(nil), buf.Bytes()...)
	out.Seeds = Extract(small)
	return out, nil
}

// resize scales a picture down (never up) to fit in maxW×maxH, averaging the pixels it covers.
func resize(src image.Image, maxW, maxH int) *image.RGBA {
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

// pixelReader gives fast access to 8-bit RGB of the common decoded image types.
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
			return m.Pix[i], m.Pix[i+1], m.Pix[i+2]
		}
	case *image.NRGBA:
		return func(x, y int) (uint8, uint8, uint8) {
			i := m.PixOffset(x, y)
			a := uint32(m.Pix[i+3])
			// transparent parts of a PNG become white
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

// exifOrientation reads the orientation a phone stores instead of rotating the pixels (1 when absent).
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	p := 2
	for p+4 <= len(data) {
		if data[p] != 0xFF {
			return 1
		}
		marker := data[p+1]
		if marker == 0xDA || marker == 0xD9 { // image data starts: no more metadata
			return 1
		}
		size := int(binary.BigEndian.Uint16(data[p+2:]))
		if size < 2 || p+2+size > len(data) {
			return 1
		}
		seg := data[p+4 : p+2+size]
		if marker == 0xE1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		p += 2 + size
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	off := int(bo.Uint32(t[4:]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[off:]))
	for i := 0; i < n; i++ {
		e := off + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:]) == 0x0112 {
			if v := int(bo.Uint16(t[e+8:])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient applies an EXIF orientation, so the photo is shown the way it was taken.
func orient(src *image.RGBA, o int) *image.RGBA {
	if o <= 1 || o > 8 {
		return src
	}
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch o {
			case 2:
				nx, ny = w-1-x, y
			case 3:
				nx, ny = w-1-x, h-1-y
			case 4:
				nx, ny = x, h-1-y
			case 5:
				nx, ny = y, x
			case 6:
				nx, ny = h-1-y, x
			case 7:
				nx, ny = h-1-y, w-1-x
			case 8:
				nx, ny = y, w-1-x
			}
			copy(dst.Pix[dst.PixOffset(nx, ny):dst.PixOffset(nx, ny)+4], src.Pix[src.PixOffset(x, y):src.PixOffset(x, y)+4])
		}
	}
	return dst
}
