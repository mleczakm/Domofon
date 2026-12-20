package theme

import (
	"encoding/json"
	"github.com/mleczakm/domofon/internal/imgenc"
	"image"
	"math"
	"sort"
	"strings"
)

// Seed is one colour found in a photo: the community may pick it as the base of its palette.
type Seed struct {
	Hex   string  `json:"hex"`
	Share float64 `json:"share"` // part of the photo it stands for, 0..1
}

// Settings is what a community keeps about its look (stored as JSON).
type Settings struct {
	Seeds []Seed `json:"seeds,omitempty"`
	Pick  int    `json:"pick"`
}

// ParseSettings reads the stored JSON; an empty or broken value means the default look.
func ParseSettings(s string) Settings {
	var out Settings
	if strings.TrimSpace(s) == "" || json.Unmarshal([]byte(s), &out) != nil {
		return Settings{}
	}
	if out.Pick < 0 || out.Pick >= len(out.Seeds) {
		out.Pick = 0
	}
	return out
}

// String is the JSON to store.
func (s Settings) String() string {
	if len(s.Seeds) == 0 {
		return ""
	}
	b, _ := json.Marshal(s)
	return string(b)
}

// Seed returns the chosen colour; ok is false when the community uses the default look.
func (s Settings) Seed() (Seed, bool) {
	if len(s.Seeds) == 0 {
		return Seed{}, false
	}
	return s.Seeds[s.Pick], true
}

type cluster struct {
	L, A, B float64
	n       int
}

// Extract finds up to five characteristic colours of a picture, the most striking first. Big calm areas
// (sky, plaster) count, but a vivid colour that covers a fair part of the photo wins over a dull one.
func Extract(img image.Image) []Seed {
	small := imgenc.Fit(img, 64, 64)
	b := small.Bounds()
	type px struct{ L, A, B float64 }
	var pts []px
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := small.PixOffset(x, y)
			L, A, B := oklab(small.Pix[i], small.Pix[i+1], small.Pix[i+2])
			pts = append(pts, px{L, A, B})
		}
	}
	if len(pts) == 0 {
		return nil
	}
	// k-means with a deterministic farthest-point start, so the same photo always gives the same palette
	const k = 8
	cs := []cluster{{pts[len(pts)/2].L, pts[len(pts)/2].A, pts[len(pts)/2].B, 0}}
	for len(cs) < k && len(cs) < len(pts) {
		best, bestD := 0, -1.0
		for i, p := range pts {
			d := math.MaxFloat64
			for _, c := range cs {
				d = math.Min(d, sq(p.L-c.L)+sq(p.A-c.A)+sq(p.B-c.B))
			}
			if d > bestD {
				best, bestD = i, d
			}
		}
		if bestD <= 1e-6 {
			break
		}
		cs = append(cs, cluster{pts[best].L, pts[best].A, pts[best].B, 0})
	}
	assign := make([]int, len(pts))
	for iter := 0; iter < 16; iter++ {
		for i, p := range pts {
			best, bestD := 0, math.MaxFloat64
			for j, c := range cs {
				if d := sq(p.L-c.L) + sq(p.A-c.A) + sq(p.B-c.B); d < bestD {
					best, bestD = j, d
				}
			}
			assign[i] = best
		}
		sum := make([]cluster, len(cs))
		for i, p := range pts {
			s := &sum[assign[i]]
			s.L, s.A, s.B, s.n = s.L+p.L, s.A+p.A, s.B+p.B, s.n+1
		}
		for j := range cs {
			if sum[j].n > 0 {
				cs[j] = cluster{sum[j].L / float64(sum[j].n), sum[j].A / float64(sum[j].n), sum[j].B / float64(sum[j].n), sum[j].n}
			} else {
				cs[j].n = 0
			}
		}
	}
	type cand struct {
		c            lch
		share, score float64
	}
	var cands []cand
	for _, c := range cs {
		if c.n == 0 {
			continue
		}
		share := float64(c.n) / float64(len(pts))
		col := lch{c.L, math.Hypot(c.A, c.B), math.Mod(math.Atan2(c.B, c.A)*180/math.Pi+360, 360)}
		// vivid and not too dark or too bright colours make a good brand; size matters, but less
		mid := 1 - math.Abs(col.L-0.6)*1.4
		score := (0.02 + col.C) * math.Sqrt(share) * math.Max(0.15, mid)
		cands = append(cands, cand{col, share, score})
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score > cands[j].score })
	var out []Seed
	var taken []lch
	for _, c := range cands {
		distinct := true
		for _, t := range taken {
			if hueGap(t, c.c) < 25 && math.Abs(t.L-c.c.L) < 0.2 || t.C < 0.03 && c.c.C < 0.03 {
				distinct = false
				break
			}
		}
		if !distinct {
			continue
		}
		taken = append(taken, c.c)
		out = append(out, Seed{Hex: c.c.Hex(), Share: math.Round(c.share*100) / 100})
		if len(out) == 5 {
			break
		}
	}
	return out
}

func sq(v float64) float64 { return v * v }

func hueGap(a, b lch) float64 {
	d := math.Abs(a.H - b.H)
	if d > 180 {
		d = 360 - d
	}
	return d
}
