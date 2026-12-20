// Package theme turns a photo of a building into the look of its community: a cover image in two sizes and
// a palette whose colours are tuned for legible text in light and dark mode.
package theme

import (
	"fmt"
	"math"
)

// lch is a colour in OKLCH: perceptual lightness (0..1), chroma and hue in degrees.
type lch struct{ L, C, H float64 }

func srgbToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func linearToSrgb(v float64) float64 {
	if v <= 0.0031308 {
		return 12.92 * v
	}
	return 1.055*math.Pow(v, 1/2.4) - 0.055
}

// oklab converts 8-bit sRGB to OKLab.
func oklab(r, g, b uint8) (L, A, B float64) {
	lr, lg, lb := srgbToLinear(float64(r)/255), srgbToLinear(float64(g)/255), srgbToLinear(float64(b)/255)
	l := math.Cbrt(0.4122214708*lr + 0.5363325363*lg + 0.0514459929*lb)
	m := math.Cbrt(0.2119034982*lr + 0.6806995451*lg + 0.1073969566*lb)
	s := math.Cbrt(0.0883024619*lr + 0.2817188376*lg + 0.6299787005*lb)
	return 0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s
}

// linear converts OKLCH to linear sRGB; values outside 0..1 mean the colour is out of gamut.
func (c lch) linear() (r, g, b float64) {
	h := c.H * math.Pi / 180
	A, B := c.C*math.Cos(h), c.C*math.Sin(h)
	l := c.L + 0.3963377774*A + 0.2158037573*B
	m := c.L - 0.1055613458*A - 0.0638541728*B
	s := c.L - 0.0894841775*A - 1.2914855480*B
	l, m, s = l*l*l, m*m*m, s*s*s
	return 4.0767416621*l - 3.3077115913*m + 0.2309699292*s,
		-1.2684380046*l + 2.6097574011*m - 0.3413193965*s,
		-0.0041960863*l - 0.7034186147*m + 1.7076147010*s
}

func inGamut(r, g, b float64) bool {
	const e = 1e-4
	return r >= -e && r <= 1+e && g >= -e && g <= 1+e && b >= -e && b <= 1+e
}

// fit lowers the chroma until the colour can be shown on an ordinary screen; hue and lightness stay.
func (c lch) fit() lch {
	for c.C > 0 {
		if r, g, b := c.linear(); inGamut(r, g, b) {
			return c
		}
		c.C -= 0.002
	}
	c.C = 0
	return c
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// rgb gives 8-bit sRGB of an in-gamut colour.
func (c lch) rgb() (uint8, uint8, uint8) {
	r, g, b := c.fit().linear()
	conv := func(v float64) uint8 { return uint8(math.Round(clamp01(linearToSrgb(clamp01(v))) * 255)) }
	return conv(r), conv(g), conv(b)
}

// Hex is the colour as #rrggbb.
func (c lch) Hex() string {
	r, g, b := c.rgb()
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

// luminance is the WCAG relative luminance.
func (c lch) luminance() float64 {
	r, g, b := c.rgb()
	return 0.2126*srgbToLinear(float64(r)/255) + 0.7152*srgbToLinear(float64(g)/255) + 0.0722*srgbToLinear(float64(b)/255)
}

// contrast is the WCAG contrast ratio of two colours.
func contrast(a, b lch) float64 {
	la, lb := a.luminance(), b.luminance()
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func fromRGB(r, g, b uint8) lch {
	L, A, B := oklab(r, g, b)
	h := math.Atan2(B, A) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return lch{L, math.Hypot(A, B), h}
}

// ParseHex reads #rrggbb.
func parseHex(s string) (lch, bool) {
	var r, g, b uint8
	if len(s) != 7 || s[0] != '#' {
		return lch{}, false
	}
	if _, err := fmt.Sscanf(s[1:], "%02x%02x%02x", &r, &g, &b); err != nil {
		return lch{}, false
	}
	return fromRGB(r, g, b), true
}
