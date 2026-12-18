package server

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fasteda/drive/internal/config"
)

func TestSweepPDFCacheRemovesStaleAndOldFormat(t *testing.T) {
	dataDir := t.TempDir()
	a := &App{Cfg: config.Config{DataDir: dataDir}}
	root := filepath.Join(dataDir, "cache", "pdf-preview")
	mk := func(name string, age time.Duration) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "pages.txt"), []byte("1"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "page-1.png"), make([]byte, 100), 0o644)
		when := time.Now().Add(-age)
		_ = os.Chtimes(filepath.Join(dir, "pages.txt"), when, when)
		_ = os.Chtimes(dir, when, when)
		return dir
	}
	fresh := mk("aaa-r160", time.Hour)
	stale := mk("bbb-r160", 31*24*time.Hour)
	legacy := mk("ccc", 2*time.Hour) // 旧格式（无 -r 后缀）
	a.sweepPDFCache(time.Now())
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh cache must be kept: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale cache must be removed")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy-format cache must be removed")
	}
}

func whiteImg(w, h int) *image.RGBA {
	src := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range src.Pix {
		src.Pix[i] = 255
	}
	return src
}

// 统计被水印改变的像素数；并返回这些像素的外接矩形。
func inked(img *image.RGBA) (n int, bounds image.Rectangle) {
	minX, minY, maxX, maxY := 1<<30, 1<<30, -1, -1
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y) != (color.RGBA{255, 255, 255, 255}) {
				n++
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if n == 0 {
		return 0, image.Rectangle{}
	}
	return n, image.Rect(minX, minY, maxX+1, maxY+1)
}

func TestStampImageFontDrawsChinese(t *testing.T) {
	if watermarkFont() == nil {
		t.Skip("no CJK font available on this machine")
	}
	out := stampImage(whiteImg(800, 600), "内部 测试 ABC", defaultWMStyle())
	if n, _ := inked(out); n == 0 {
		t.Fatalf("watermark produced no pixels")
	}
	if bakeableWMText("A 中文 B", "x") != "A 中文 B" {
		t.Fatalf("CJK should be bakeable when a vector font is present")
	}
}

// 间距：间距越大，水印越稀疏（被覆盖的像素越少）；间距为 0 时更密。
func TestStampMaskGapControlsDensity(t *testing.T) {
	mask := bitmapWMMask("CONFIDENTIAL", 2)
	src := whiteImg(900, 700)
	dense, _ := inked(stampMask(src, mask, wmStyle{Angle: 0, GapX: 0, GapY: 0, FontSize: 14}, 1))
	mid, _ := inked(stampMask(src, mask, wmStyle{Angle: 0, GapX: 60, GapY: 50, FontSize: 14}, 1))
	sparse, _ := inked(stampMask(src, mask, wmStyle{Angle: 0, GapX: 300, GapY: 250, FontSize: 14}, 1))
	if !(dense > mid && mid > sparse && sparse > 0) {
		t.Fatalf("density should fall as gaps grow: %d %d %d", dense, mid, sparse)
	}
}

// 角度：0° 时文字行是水平的（同一行的墨迹纵向范围很窄）；倾斜后墨迹纵向范围明显变大。
func TestStampMaskAngleRotates(t *testing.T) {
	mask := bitmapWMMask("CONFIDENTIAL", 2)
	// 只画一个文字大小的区域内的水印：用很大的间距让图里只剩 ~1 个文字
	st := wmStyle{GapX: 600, GapY: 600, FontSize: 14}
	src := whiteImg(300, 300)
	st.Angle = 0
	_, flat := inked(stampMask(src, mask, st, 1))
	st.Angle = 60
	_, tilt := inked(stampMask(src, mask, st, 1))
	if flat.Dy() >= tilt.Dy() {
		t.Fatalf("tilted text should span more rows: flat=%v tilt=%v", flat, tilt)
	}
	// 顺时针为正：60° 时文字沿右下方向延伸（越靠右越靠下）。取墨迹左半部与右半部的平均 y。
	img := stampMask(src, mask, st, 1)
	var lSum, lN, rSum, rN float64
	mid := (tilt.Min.X + tilt.Max.X) / 2
	for y := 0; y < 300; y++ {
		for x := 0; x < 300; x++ {
			if img.RGBAAt(x, y) != (color.RGBA{255, 255, 255, 255}) {
				if x < mid {
					lSum += float64(y)
					lN++
				} else {
					rSum += float64(y)
					rN++
				}
			}
		}
	}
	if lN == 0 || rN == 0 || rSum/rN <= lSum/lN {
		t.Fatalf("positive angle should rotate clockwise (right side lower): l=%.1f r=%.1f", lSum/lN, rSum/rN)
	}
}

func TestWMStyleRoundTripAndClamp(t *testing.T) {
	s := wmStyle{Angle: -45.5, GapX: 80, GapY: 20, FontSize: 18}
	if got := parseWMStyle(s.String()); got != s {
		t.Fatalf("round trip: %+v != %+v", got, s)
	}
	c := wmStyle{Angle: 725, GapX: -5, GapY: 99999, FontSize: 1}.clamp()
	if c.Angle != 5 || c.GapX != 0 || c.GapY != wmMaxGap || c.FontSize != wmMinFont {
		t.Fatalf("clamp: %+v", c)
	}
	if parseWMStyle("garbage") != defaultWMStyle() {
		t.Fatalf("bad input should give defaults")
	}
}
