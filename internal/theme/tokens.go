package theme

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

var (
	white  = lch{1, 0, 0}
	darkBg = lch{0.17, 0.01, 250}
	// text on primary buttons in dark mode
	darkOnBrand = lch{0.2, 0.02, 180}
)

// Tokens are the CSS custom properties of a palette, for light and dark mode.
type Tokens struct {
	Light, Dark map[string]string
	// ThemeColor is the browser bar colour (light mode).
	ThemeColor, ThemeColorDark string
}

// Build derives the whole palette from one colour. Every pair used for text keeps WCAG AA contrast:
// white on the brand colour in light mode, dark text on it in dark mode, brand text on the backgrounds.
func Build(seedHex string) (Tokens, bool) {
	seed, ok := parseHex(seedHex)
	if !ok {
		return Tokens{}, false
	}
	h := seed.H
	c := math.Min(0.15, math.Max(0.07, seed.C))
	if seed.C < 0.03 { // a grey photo gives a calm, almost neutral palette
		c = 0.035
	}
	// light: the darkest lightness from the top that still reads white text at 4.6:1
	brand := lch{0.64, c, h}.fit()
	for brand.L > 0.3 && contrast(white, brand) < 4.6 {
		brand.L -= 0.01
		brand = lch{brand.L, c, h}.fit()
	}
	ink := lch{brand.L - 0.1, c * 0.9, h}.fit()
	soft := lch{0.955, math.Min(c*0.3, 0.035), h}.fit()
	bg := lch{0.975, math.Min(c*0.08, 0.008), h}.fit()
	surface2 := lch{0.985, math.Min(c*0.05, 0.005), h}.fit()
	line := lch{0.905, math.Min(c*0.1, 0.012), h}.fit()
	accent := lch{brand.L + 0.06, c, math.Mod(h+38, 360)}.fit()

	// dark: bright enough for dark text on it and to stand out on the dark background
	dbrand := lch{0.66, c, h}.fit()
	for dbrand.L < 0.92 && (contrast(dbrand, darkOnBrand) < 4.8 || contrast(dbrand, darkBg) < 5) {
		dbrand.L += 0.01
		dbrand = lch{dbrand.L, c, h}.fit()
	}
	dink := lch{math.Min(0.94, dbrand.L+0.1), c * 0.8, h}.fit()
	dsoft := lch{0.27, math.Min(c*0.35, 0.05), h}.fit()
	dbg := lch{0.165, math.Min(c*0.12, 0.012), h}.fit()
	dsurface := lch{0.205, math.Min(c*0.12, 0.013), h}.fit()
	dsurface2 := lch{0.23, math.Min(c*0.12, 0.014), h}.fit()
	dline := lch{0.31, math.Min(c*0.12, 0.016), h}.fit()
	daccent := lch{dbrand.L, c, math.Mod(h+38, 360)}.fit()

	return Tokens{
		Light: map[string]string{
			"--brand": brand.Hex(), "--brand-ink": ink.Hex(), "--brand-soft": soft.Hex(), "--accent": accent.Hex(),
			"--bg": bg.Hex(), "--surface-2": surface2.Hex(), "--line": line.Hex(), "--brand-glow": brand.Hex() + "33",
		},
		Dark: map[string]string{
			"--brand": dbrand.Hex(), "--brand-ink": dink.Hex(), "--brand-soft": dsoft.Hex(), "--accent": daccent.Hex(),
			"--bg": dbg.Hex(), "--surface": dsurface.Hex(), "--surface-2": dsurface2.Hex(), "--line": dline.Hex(), "--brand-glow": dbrand.Hex() + "40",
		},
		ThemeColor:     brand.Hex(),
		ThemeColorDark: dbg.Hex(),
	}, true
}

// CSS is a style sheet that overrides the default colours. It is made only of generated hex values.
func (t Tokens) CSS() string {
	var b strings.Builder
	block := func(m map[string]string) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s:%s;", k, m[k])
		}
	}
	b.WriteString(":root{")
	block(t.Light)
	b.WriteString("}@media (prefers-color-scheme: dark){:root{")
	block(t.Dark)
	b.WriteString("}}")
	return b.String()
}
