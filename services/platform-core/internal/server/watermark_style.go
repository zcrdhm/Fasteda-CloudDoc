package server

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// 水印样式：倾斜角度、横向/纵向间距、字号。
// 角度单位为度，与 CSS rotate() 一致：正数顺时针，负数逆时针（默认 -28°）。
// 间距指相邻两个水印文字之间的空白（px，以 840px 宽的预览页为基准，服务端烧录时按图片宽度等比放大）。
type wmStyle struct {
	Angle    float64
	GapX     int
	GapY     int
	FontSize int
}

const (
	wmDefAngle    = -28.0
	wmDefGapX     = 60
	wmDefGapY     = 50
	wmDefFontSize = 14
	wmMaxGap      = 600
	wmMinFont     = 8
	wmMaxFont     = 96
)

func defaultWMStyle() wmStyle {
	return wmStyle{Angle: wmDefAngle, GapX: wmDefGapX, GapY: wmDefGapY, FontSize: wmDefFontSize}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// normAngle 把角度规整到 [-180, 180]。
func normAngle(a float64) float64 {
	if math.IsNaN(a) || math.IsInf(a, 0) {
		return wmDefAngle
	}
	a = math.Mod(a, 360)
	if a > 180 {
		a -= 360
	}
	if a < -180 {
		a += 360
	}
	return math.Round(a*10) / 10
}

func (s wmStyle) clamp() wmStyle {
	s.Angle = normAngle(s.Angle)
	s.GapX = clampInt(s.GapX, 0, wmMaxGap)
	s.GapY = clampInt(s.GapY, 0, wmMaxGap)
	s.FontSize = clampInt(s.FontSize, wmMinFont, wmMaxFont)
	return s
}

// String 紧凑序列化（用于带签名的下载链接）。
func (s wmStyle) String() string {
	s = s.clamp()
	return fmt.Sprintf("%s,%d,%d,%d", strconv.FormatFloat(s.Angle, 'f', -1, 64), s.GapX, s.GapY, s.FontSize)
}

func parseWMStyle(v string) wmStyle {
	d := defaultWMStyle()
	parts := strings.Split(v, ",")
	if len(parts) != 4 {
		return d
	}
	ang, err1 := strconv.ParseFloat(parts[0], 64)
	gx, err2 := strconv.Atoi(parts[1])
	gy, err3 := strconv.Atoi(parts[2])
	fs, err4 := strconv.Atoi(parts[3])
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return d
	}
	return wmStyle{Angle: ang, GapX: gx, GapY: gy, FontSize: fs}.clamp()
}

// loadTenantWMStyle 读取租户默认水印样式；未设置的项使用默认值。
func (a *App) loadTenantWMStyle(tenantID string) wmStyle {
	s := defaultWMStyle()
	var ang *float64
	var gx, gy, fs *int
	_ = a.Store.DB.QueryRow(`SELECT watermark_angle, watermark_gap_x, watermark_gap_y, watermark_font_size FROM tenant_settings WHERE tenant_id=?`, tenantID).
		Scan(&ang, &gx, &gy, &fs)
	if ang != nil {
		s.Angle = *ang
	}
	if gx != nil {
		s.GapX = *gx
	}
	if gy != nil {
		s.GapY = *gy
	}
	if fs != nil {
		s.FontSize = *fs
	}
	return s.clamp()
}

// withStyle 把样式写入水印策略（JSON 下发给前端）。
func (p watermarkPolicy) withStyle(s wmStyle) watermarkPolicy {
	s = s.clamp()
	p.Angle, p.GapX, p.GapY, p.FontSize = s.Angle, s.GapX, s.GapY, s.FontSize
	return p
}

func (p watermarkPolicy) style() wmStyle {
	return wmStyle{Angle: p.Angle, GapX: p.GapX, GapY: p.GapY, FontSize: p.FontSize}.clamp()
}
