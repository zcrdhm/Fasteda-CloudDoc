package server

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// 水印字体：位图字体只能画 ASCII，中文水印需要矢量 CJK 字体。
// 优先取环境变量 FASTEDA_WATERMARK_FONT；否则在系统常见位置查找（Noto/思源/文泉驿/微软雅黑/苹方）。
// 找不到时回退到内置位图字体（仅 ASCII），不影响服务启动。

var (
	wmFontOnce sync.Once
	wmFont     *opentype.Font
)

var wmFontCandidates = []string{
	"/usr/share/fonts/**/NotoSansCJK*-Regular.otf",
	"/usr/share/fonts/**/NotoSansCJK*-Regular.ttc",
	"/usr/share/fonts/**/NotoSansCJKsc-Regular.otf",
	"/usr/share/fonts/**/SourceHanSansSC-Regular.otf",
	"/usr/share/fonts/**/wqy-microhei.ttc",
	"/usr/share/fonts/**/wqy-zenhei.ttc",
	"/usr/share/fonts/**/*CJK*Regular*.otf",
	"/usr/share/fonts/**/*CJK*Regular*.ttc",
	"/System/Library/Fonts/PingFang.ttc",
	"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
	"C:/Windows/Fonts/msyh.ttc",
	"C:/Windows/Fonts/simhei.ttf",
}

func loadWatermarkFont() *opentype.Font {
	var paths []string
	if p := os.Getenv("FASTEDA_WATERMARK_FONT"); p != "" {
		paths = append(paths, p)
	}
	for _, pat := range wmFontCandidates {
		if m, _ := filepath.Glob(pat); len(m) > 0 {
			paths = append(paths, m...)
		}
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if f, err := opentype.Parse(data); err == nil {
			return f
		}
		if c, err := opentype.ParseCollection(data); err == nil && c.NumFonts() > 0 {
			if f, err := c.Font(0); err == nil {
				return f
			}
		}
	}
	return nil
}

// watermarkFont 返回已加载的矢量水印字体，没有则为 nil。
func watermarkFont() *opentype.Font {
	wmFontOnce.Do(func() { wmFont = loadWatermarkFont() })
	return wmFont
}

// renderWatermarkMask 把文字渲染成 alpha 蒙版（用于叠加到任意尺寸的图片上）。
func renderWatermarkMask(f *opentype.Font, text string, px float64) (*image.Alpha, error) {
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: px, DPI: 72, Hinting: font.HintingNone})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	m := face.Metrics()
	adv := font.MeasureString(face, text).Ceil()
	asc, desc := m.Ascent.Ceil(), m.Descent.Ceil()
	w, h := adv+8, asc+desc+8
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	d := &font.Drawer{Dst: mask, Src: image.Opaque, Face: face, Dot: fixed.P(4, asc+4)}
	d.DrawString(text)
	return mask, nil
}

// wmTextMask 把水印文字渲染成 alpha 蒙版：有矢量字体用矢量字体（支持中文），否则回退 5x7 位图字体（仅 ASCII）。
func wmTextMask(text string, fontPx float64) *image.Alpha {
	if f := watermarkFont(); f != nil {
		if m, err := renderWatermarkMask(f, text, fontPx); err == nil {
			return m
		}
	}
	return bitmapWMMask(text, maxInt(1, int(math.Round(fontPx/8))))
}

// bitmapWMMask 用内置 5x7 位图字体生成蒙版。
func bitmapWMMask(text string, scale int) *image.Alpha {
	runes := []rune(strings.ToUpper(text))
	w, h := len(runes)*6*scale+8, 7*scale+8
	m := image.NewAlpha(image.Rect(0, 0, w, h))
	x := 4
	for _, r := range runes {
		g, ok := wmGlyphs[r]
		if !ok {
			if r > 127 {
				g = wmGlyphs['-']
			} else {
				g = wmGlyphs[' ']
			}
		}
		for row := 0; row < 7; row++ {
			for col := 0; col < 5; col++ {
				if (g[row]>>(4-col))&1 == 1 {
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							m.SetAlpha(x+col*scale+dx, 4+row*scale+dy, color.Alpha{A: 255})
						}
					}
				}
			}
		}
		x += 6 * scale
	}
	return m
}

func floorDiv(a, b float64) float64 { return math.Floor(a / b) }

// stampMask 把文字蒙版按样式平铺到图片上：
// 整张“水印网格”绕图片中心旋转 Angle 度（顺时针为正），奇数行错开半格；
// 相邻文字之间留出 GapX / GapY 的空白（按图片宽度相对 840px 等比放大）。
// 对每个输出像素反向映射到网格坐标，因此任意角度、任意间距都是 O(像素数)。
func stampMask(src image.Image, mask *image.Alpha, st wmStyle, scale float64) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	mw, mh := float64(mask.Bounds().Dx()), float64(mask.Bounds().Dy())
	if mw < 1 || mh < 1 {
		return dst
	}
	st = st.clamp()
	cw := mw + float64(st.GapX)*scale
	ch := mh + float64(st.GapY)*scale
	rad := st.Angle * math.Pi / 180
	cosA, sinA := math.Cos(rad), math.Sin(rad)
	cx, cy := float64(b.Dx())/2, float64(b.Dy())/2
	const baseAlpha = 72.0
	const gray = 120
	for py := 0; py < b.Dy(); py++ {
		for px := 0; px < b.Dx(); px++ {
			dx, dy := float64(px)+0.5-cx, float64(py)+0.5-cy
			u := dx*cosA + dy*sinA
			v := -dx*sinA + dy*cosA
			row := floorDiv(v, ch)
			lv := v - row*ch
			if lv >= mh {
				continue
			}
			uu := u
			if int64(row)&1 != 0 {
				uu += cw / 2
			}
			lu := uu - floorDiv(uu, cw)*cw
			if lu >= mw {
				continue
			}
			a := sampleAlpha(mask, lu-0.5, lv-0.5)
			if a <= 0 {
				continue
			}
			blendPixel(dst, b.Min.X+px, b.Min.Y+py, color.NRGBA{R: gray, G: gray, B: gray, A: uint8(baseAlpha * a / 255)})
		}
	}
	return dst
}

// sampleAlpha 对蒙版做双线性采样，返回 0..255。
func sampleAlpha(m *image.Alpha, x, y float64) float64 {
	x0, y0 := math.Floor(x), math.Floor(y)
	fx, fy := x-x0, y-y0
	at := func(ix, iy float64) float64 {
		p := image.Pt(int(ix), int(iy))
		if !p.In(m.Bounds()) {
			return 0
		}
		return float64(m.AlphaAt(p.X, p.Y).A)
	}
	return at(x0, y0)*(1-fx)*(1-fy) + at(x0+1, y0)*fx*(1-fy) + at(x0, y0+1)*(1-fx)*fy + at(x0+1, y0+1)*fx*fy
}
