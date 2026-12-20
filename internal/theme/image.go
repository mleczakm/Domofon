package theme

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg" // JPEG and PNG photos are accepted
	_ "image/png"

	"github.com/gen2brain/webp"
	"github.com/mleczakm/domofon/internal/imgenc"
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
	ErrFormat = errors.New("Zdjęcie musi być w formacie JPEG, PNG albo WebP.")
	ErrSize   = errors.New("Zdjęcie jest za duże: najwyżej 15 MB i 60 megapikseli.")
	ErrSmall  = errors.New("Zdjęcie jest za małe: krótszy bok musi mieć co najmniej 320 pikseli.")
)

// Cover is a processed photo: two WebP sizes without any metadata (no location, no camera data) and the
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
	isWebP := len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP"
	var cfg image.Config
	var format string
	var err error
	if isWebP {
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
		format = "webp"
	} else {
		cfg, format, err = image.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil || format != "jpeg" && format != "png" && format != "webp" {
		return Cover{}, ErrFormat
	}
	if cfg.Width*cfg.Height > maxPixels {
		return Cover{}, ErrSize
	}
	if min(cfg.Width, cfg.Height) < minSide {
		return Cover{}, ErrSmall
	}
	var img image.Image
	if isWebP {
		img, err = webp.Decode(bytes.NewReader(data))
	} else {
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return Cover{}, ErrFormat
	}
	orientation := 1
	if format == "jpeg" {
		orientation = exifOrientation(data)
	}
	large := orient(imgenc.Fit(img, LargeSide, LargeSide), orientation)
	small := imgenc.Fit(large, SmallSide, SmallSide)
	var out Cover
	if out.Large, err = imgenc.WebP(large, 80); err != nil {
		return Cover{}, err
	}
	if out.Small, err = imgenc.WebP(small, 76); err != nil {
		return Cover{}, err
	}
	out.Seeds = Extract(small)
	return out, nil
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
