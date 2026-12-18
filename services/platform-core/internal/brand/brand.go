// Package brand renders the Fasteda logo (with the bold capital "D" mark) at any size.
// The transparent base logo (logo.png) is derived from assets/brand/fasteda-logo-original.jpg by cmd/mklogo.
package brand

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/png"
	"math"
)

//go:embed logo.png
var logoPNG []byte

var base *image.NRGBA

func init() {
	img, err := png.Decode(bytes.NewReader(logoPNG))
	if err != nil {
		panic("brand: bad embedded logo: " + err.Error())
	}
	b := img.Bounds()
	base = image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			base.Set(x, y, img.At(x, y))
		}
	}
}

// "D" geometry, in unit coordinates of the logo square.
const (
	dHeight        = 0.60
	dWidth         = 0.52
	dStroke        = 0.135
	dOutline       = 0.024
	counterOpacity = 0.9
	dCenterX       = 0.50
	dCenterY       = 0.50
)

var (
	dOutlineColor = [3]float64{0x1b, 0x1f, 0x24}
	dFillColor    = [3]float64{255, 255, 255}
)

// sdD is the exact signed distance to a convex "D": a rectangle whose right end is a half disc.
func sdD(x, y, x0, xc, y0, y1 float64) float64 {
	yc := (y0 + y1) / 2
	r := (y1 - y0) / 2
	if x > xc {
		return math.Hypot(x-xc, y-yc) - r
	}
	dx := x0 - x
	dy := math.Abs(y-yc) - r
	if dx > 0 || dy > 0 {
		return math.Hypot(math.Max(dx, 0), math.Max(dy, 0))
	}
	return math.Max(dx, dy)
}

// glyphDist returns the signed distances to the outer D and to its counter (inner hole), in unit coordinates.
func glyphDist(x, y float64) (outer, counter float64) {
	x0 := dCenterX - dWidth/2
	x1 := dCenterX + dWidth/2
	y0 := dCenterY - dHeight/2
	y1 := dCenterY + dHeight/2
	ro := dHeight / 2
	xc := x1 - ro
	outer = sdD(x, y, x0, xc, y0, y1)
	counter = sdD(x, y, x0+dStroke, xc, y0+dStroke, y1-dStroke)
	return
}

func bilinear(src *image.NRGBA, u, v float64) (r, g, b, a float64) {
	bd := src.Bounds()
	w, h := float64(bd.Dx()), float64(bd.Dy())
	u = math.Max(0, math.Min(w-1, u))
	v = math.Max(0, math.Min(h-1, v))
	x0, y0 := int(u), int(v)
	x1, y1 := min(x0+1, bd.Dx()-1), min(y0+1, bd.Dy()-1)
	fx, fy := u-float64(x0), v-float64(y0)
	for i, wgt := range [4]float64{(1 - fx) * (1 - fy), fx * (1 - fy), (1 - fx) * fy, fx * fy} {
		px := [4][2]int{{x0, y0}, {x1, y0}, {x0, y1}, {x1, y1}}[i]
		c := src.NRGBAAt(bd.Min.X+px[0], bd.Min.Y+px[1])
		al := float64(c.A) / 255
		r += wgt * float64(c.R) * al
		g += wgt * float64(c.G) * al
		b += wgt * float64(c.B) * al
		a += wgt * al
	}
	return
}

// Mark renders the logo at size×size (premultiplied RGBA). withD overlays the capital D.
func Mark(size int, withD bool) *image.RGBA {
	const ss = 3
	out := image.NewRGBA(image.Rect(0, 0, size, size))
	bw := float64(base.Bounds().Dx())
	for py := 0; py < size; py++ {
		for px := 0; px < size; px++ {
			var sr, sg, sb, sa float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					ux := (float64(px) + (float64(sx)+0.5)/ss) / float64(size)
					uy := (float64(py) + (float64(sy)+0.5)/ss) / float64(size)
					r, g, b, a := bilinear(base, ux*bw-0.5, uy*bw-0.5)
					r, g, b = r*255/255, g*255/255, b*255/255 // premultiplied, 0..255
					if withD {
						so, sc := glyphDist(ux, uy)
						k := float64(size) * ss // unit -> sample pixels
						so, sc = so*k, sc*k
						ol := dOutline * k
						if so < ol+1.5 {
							d := math.Max(so, -sc) // glyph distance (outer minus counter)
							// 1) the counter is a pale plate so the logo behind doesn't clutter the letter
							r, g, b, a = over(r, g, b, a, dFillColor, clamp01(0.5-sc)*clamp01(0.5-(so-ol))*counterOpacity)
							// 2) dark outline = glyph dilated by the outline width
							r, g, b, a = over(r, g, b, a, dOutlineColor, clamp01(0.5-(d-ol)))
							// 3) solid white strokes
							r, g, b, a = over(r, g, b, a, dFillColor, clamp01(0.5-d))
						}
					}
					sr, sg, sb, sa = sr+r, sg+g, sb+b, sa+a
				}
			}
			n := float64(ss * ss)
			out.SetRGBA(px, py, color.RGBA{uint8(sr/n + 0.5), uint8(sg/n + 0.5), uint8(sb/n + 0.5), uint8(sa/n*255 + 0.5)})
		}
	}
	return out
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// over composites colour c at coverage cov (0..1) over a premultiplied pixel (rgb in 0..255, a in 0..1).
func over(r, g, b, a float64, c [3]float64, cov float64) (float64, float64, float64, float64) {
	if cov <= 0 {
		return r, g, b, a
	}
	return c[0]*cov + r*(1-cov), c[1]*cov + g*(1-cov), c[2]*cov + b*(1-cov), cov + a*(1-cov)
}

// PNG returns the rendered mark encoded as PNG.
func PNG(size int, withD bool) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, Mark(size, withD))
	return buf.Bytes()
}
