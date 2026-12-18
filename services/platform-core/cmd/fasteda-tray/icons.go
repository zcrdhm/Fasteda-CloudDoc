package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"runtime"
	"sync"

	"github.com/fasteda/drive/internal/brand"
)

// Tray icons: a filled rounded-square plate (so the tray slot is fully occupied like other apps)
// with the Fasteda "D" logo and a status badge. 128px source; Linux also publishes 24/48 theme icons.

const (
	iconSize     = 128
	syncFrames   = 8
	iconSamples  = 3
	arcSweepDeg  = 270.0
	arcRadius    = 17.0 // in 64-space glyph coords
	arcThickness = 6.0
)

var (
	stateColors = map[string]color.RGBA{
		"idle":         {0x10, 0xb9, 0x81, 0xff},
		"syncing":      {0x3b, 0x82, 0xf6, 0xff},
		"paused":       {0xf5, 0x9e, 0x0b, 0xff},
		"error":        {0xef, 0x44, 0x44, 0xff},
		"unconfigured": {0x94, 0xa3, 0xb8, 0xff},
	}
	plateColor  = color.RGBA{0x14, 0x18, 0x1e, 0xff}
	iconCache   = map[string][]byte{}
	iconCacheMu sync.Mutex
)

func distSeg(px, py, ax, ay, bx, by float64) float64 {
	vx, vy := bx-ax, by-ay
	l2 := vx*vx + vy*vy
	t := 0.0
	if l2 > 0 {
		t = ((px-ax)*vx + (py-ay)*vy) / l2
		t = math.Max(0, math.Min(1, t))
	}
	dx, dy := px-(ax+t*vx), py-(ay+t*vy)
	return math.Hypot(dx, dy)
}

func glyph(state string, frame int, x, y float64) bool {
	switch state {
	case "idle":
		return distSeg(x, y, 18, 33, 28, 43) <= 3.4 || distSeg(x, y, 28, 43, 46, 22) <= 3.4
	case "paused":
		return (x >= 21 && x <= 29 && y >= 19 && y <= 45) || (x >= 35 && x <= 43 && y >= 19 && y <= 45)
	case "error":
		return (x >= 29 && x <= 35 && y >= 15 && y <= 38) || math.Hypot(x-32, y-46) <= 4.2
	case "unconfigured":
		return math.Hypot(x-19, y-32) <= 4 || math.Hypot(x-32, y-32) <= 4 || math.Hypot(x-45, y-32) <= 4
	case "syncing":
		d := math.Hypot(x-32, y-32)
		if math.Abs(d-arcRadius) > arcThickness/2 {
			return false
		}
		ang := math.Atan2(y-32, x-32) * 180 / math.Pi
		start := float64(frame%syncFrames) * (360.0 / syncFrames)
		rel := math.Mod(ang-start+720, 360)
		return rel <= arcSweepDeg
	}
	return false
}

const (
	badgeR    = 22.0
	badgeRing = 3.5
)

func badgeCenter() (float64, float64) {
	return float64(iconSize) - badgeR - 4, float64(iconSize) - badgeR - 4
}

func sdRoundRect(x, y, size, radius float64) float64 {
	pad := 1.0
	cx, cy := size/2, size/2
	hw, hh := size/2-pad-radius, size/2-pad-radius
	dx := math.Abs(x-cx) - hw
	dy := math.Abs(y-cy) - hh
	return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - radius
}

// scaleOnto composites premultiplied src onto dst, letterboxed with the given margin.
func scaleOnto(dst, src *image.RGBA, margin float64) {
	sw, sh := float64(src.Bounds().Dx()), float64(src.Bounds().Dy())
	inner := float64(dst.Bounds().Dx()) - 2*margin
	if inner <= 1 {
		return
	}
	for py := 0; py < dst.Bounds().Dy(); py++ {
		for px := 0; px < dst.Bounds().Dx(); px++ {
			ux := (float64(px) - margin) / inner
			uy := (float64(py) - margin) / inner
			if ux < 0 || uy < 0 || ux > 1 || uy > 1 {
				continue
			}
			sx := ux * (sw - 1)
			sy := uy * (sh - 1)
			x0, y0 := int(sx), int(sy)
			x1, y1 := min(x0+1, int(sw)-1), min(y0+1, int(sh)-1)
			fx, fy := sx-float64(x0), sy-float64(y0)
			var r, g, b, a float64
			for i, w := range [4]float64{(1 - fx) * (1 - fy), fx * (1 - fy), (1 - fx) * fy, fx * fy} {
				p := [4][2]int{{x0, y0}, {x1, y0}, {x0, y1}, {x1, y1}}[i]
				c := src.RGBAAt(p[0], p[1])
				r += w * float64(c.R)
				g += w * float64(c.G)
				b += w * float64(c.B)
				a += w * float64(c.A)
			}
			if a < 1 {
				continue
			}
			d := dst.RGBAAt(px, py)
			inv := 1 - a/255
			dst.SetRGBA(px, py, color.RGBA{
				R: uint8(math.Min(255, r+float64(d.R)*inv+0.5)),
				G: uint8(math.Min(255, g+float64(d.G)*inv+0.5)),
				B: uint8(math.Min(255, b+float64(d.B)*inv+0.5)),
				A: uint8(math.Min(255, a+float64(d.A)*inv+0.5)),
			})
		}
	}
}

func renderIcon(state string, frame int) *image.RGBA {
	col, ok := stateColors[state]
	if !ok {
		col = stateColors["unconfigured"]
	}
	img := image.NewRGBA(image.Rect(0, 0, iconSize, iconSize))
	radius := float64(iconSize) * 0.22
	n := float64(iconSamples * iconSamples)

	for py := 0; py < iconSize; py++ {
		for px := 0; px < iconSize; px++ {
			var cov float64
			for sy := 0; sy < iconSamples; sy++ {
				for sx := 0; sx < iconSamples; sx++ {
					x := float64(px) + (float64(sx)+0.5)/iconSamples
					y := float64(py) + (float64(sy)+0.5)/iconSamples
					cov += math.Max(0, math.Min(1, 0.5-sdRoundRect(x, y, float64(iconSize), radius)))
				}
			}
			cov /= n
			if cov <= 0 {
				continue
			}
			img.SetRGBA(px, py, color.RGBA{
				R: uint8(float64(plateColor.R) * cov),
				G: uint8(float64(plateColor.G) * cov),
				B: uint8(float64(plateColor.B) * cov),
				A: uint8(255 * cov),
			})
		}
	}

	scaleOnto(img, brand.Mark(iconSize, true), float64(iconSize)*0.06)

	bx, by := badgeCenter()
	for py := 0; py < iconSize; py++ {
		for px := 0; px < iconSize; px++ {
			var br, bg, bb, ba float64
			for sy := 0; sy < iconSamples; sy++ {
				for sx := 0; sx < iconSamples; sx++ {
					x := float64(px) + (float64(sx)+0.5)/iconSamples
					y := float64(py) + (float64(sy)+0.5)/iconSamples
					d := math.Hypot(x-bx, y-by)
					if d > badgeR+badgeRing {
						continue
					}
					var r, g, b float64 = 255, 255, 255
					if d <= badgeR {
						r, g, b = float64(col.R), float64(col.G), float64(col.B)
						k := 30.0 / badgeR
						if glyph(state, frame, 32+(x-bx)*k, 32+(y-by)*k) {
							r, g, b = 255, 255, 255
						}
					}
					br, bg, bb, ba = br+r, bg+g, bb+b, ba+1
				}
			}
			if ba == 0 {
				continue
			}
			cov := ba / n
			dst := img.RGBAAt(px, py)
			inv := 1 - cov
			img.SetRGBA(px, py, color.RGBA{
				R: uint8(math.Min(255, br/ba*cov+float64(dst.R)*inv)),
				G: uint8(math.Min(255, bg/ba*cov+float64(dst.G)*inv)),
				B: uint8(math.Min(255, bb/ba*cov+float64(dst.B)*inv)),
				A: uint8(math.Min(255, cov*255+float64(dst.A)*inv)),
			})
		}
	}
	return img
}

// resizeNearest produces a size×size PNG from the 128px master (crisp enough for 24/48 tray theme icons).
func resizePNG(src *image.RGBA, size int) []byte {
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	sw := src.Bounds().Dx()
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// box filter
			x0, x1 := x*sw/size, (x+1)*sw/size
			y0, y1 := y*sw/size, (y+1)*sw/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if y1 <= y0 {
				y1 = y0 + 1
			}
			var r, g, b, a, n float64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					c := src.RGBAAt(xx, yy)
					r += float64(c.R)
					g += float64(c.G)
					b += float64(c.B)
					a += float64(c.A)
					n++
				}
			}
			dst.SetRGBA(x, y, color.RGBA{uint8(r/n + .5), uint8(g/n + .5), uint8(b/n + .5), uint8(a/n + .5)})
		}
	}
	return pngBytes(dst)
}

func pngBytes(img image.Image) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func icoWrap(p []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, [3]uint16{0, 1, 1})
	w, h := byte(iconSize), byte(iconSize)
	if iconSize >= 256 {
		w, h = 0, 0
	}
	buf.Write([]byte{w, h, 0, 0})
	_ = binary.Write(&buf, binary.LittleEndian, [2]uint16{1, 32})
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(p)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(22))
	buf.Write(p)
	return buf.Bytes()
}

func trayIcon(state string, frame int) []byte {
	if state != "syncing" {
		frame = 0
	}
	key := state + "/" + string(rune('0'+frame%syncFrames))
	iconCacheMu.Lock()
	defer iconCacheMu.Unlock()
	if b, ok := iconCache[key]; ok {
		return b
	}
	b := pngBytes(renderIcon(state, frame))
	if runtime.GOOS == "windows" {
		b = icoWrap(b)
	}
	iconCache[key] = b
	return b
}

// trayIconSized returns a PNG of the given pixel size (used for Linux theme icons).
func trayIconSized(state string, frame, size int) []byte {
	if state != "syncing" {
		frame = 0
	}
	img := renderIcon(state, frame)
	if size == iconSize {
		return pngBytes(img)
	}
	return resizePNG(img, size)
}
