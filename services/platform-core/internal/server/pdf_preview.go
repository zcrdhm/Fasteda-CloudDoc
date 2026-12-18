package server

// 内置 PDF 预览：用系统自带的 pdftoppm（poppler-utils）把每一页渲成 PNG，
// 预览接口只下发页面图片，不把原 PDF 交给浏览器查看器。
// 这样可以叠水印，并配合 allow_download 做到「可看不可下」。

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fasteda/drive/internal/filetype"
)

const (
	pdfPreviewMaxBytes = 80 << 20 // 80MB
	pdfPreviewMaxPages = 100
	pdfPreviewDPI      = 160 // 放大查看需要足够清晰的页图
)

var (
	pdfToolOnce sync.Once
	pdfToolPath string
	pdfToolErr  error

	pdfRenderMu sync.Map // hash -> *sync.Mutex
)

func findPDFToPPM() (string, error) {
	pdfToolOnce.Do(func() {
		if p := os.Getenv("FASTEDA_PDFTOPPM"); p != "" {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				pdfToolPath = p
				return
			}
			pdfToolErr = fmt.Errorf("FASTEDA_PDFTOPPM=%s not found", p)
			return
		}
		p, err := exec.LookPath("pdftoppm")
		if err != nil {
			pdfToolErr = fmt.Errorf("未找到 pdftoppm（请安装 poppler-utils，或设置 FASTEDA_PDFTOPPM）")
			return
		}
		pdfToolPath = p
	})
	return pdfToolPath, pdfToolErr
}

// pdfInflight 记录正在后台渲染的文件（hash -> 完成通道），避免同一文件被并发渲染多次。
var pdfInflight sync.Map

// startPDFRender 在后台渲染 hash 对应的页图；若已在渲染则复用。返回的通道在渲染结束（成功或失败）后关闭。
func (a *App) startPDFRender(hash string) <-chan struct{} {
	ch := make(chan struct{})
	if v, loaded := pdfInflight.LoadOrStore(hash, ch); loaded {
		return v.(chan struct{})
	}
	go func() {
		defer close(ch)
		defer pdfInflight.Delete(hash)
		if _, err := a.ensurePDFPages(hash); err != nil {
			log.Printf("pdf preview render %s: %v", hash, err)
		}
	}()
	return ch
}

// pdfCacheLimits：页图缓存的保留策略。
const (
	pdfCacheMaxAge   = 30 * 24 * time.Hour
	pdfCacheMaxTotal = 2 << 30 // 2GB
)

// startPDFCacheJanitor 定期清理页图缓存：删除旧格式目录、超过保留天数的目录，并在总量超限时从最久未访问的开始删。
func (a *App) startPDFCacheJanitor() {
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for range t.C {
			a.sweepPDFCache(time.Now())
		}
	}()
}

type pdfCacheEntry struct {
	dir   string
	size  int64
	atime time.Time
}

func (a *App) sweepPDFCache(now time.Time) {
	root := filepath.Join(a.Cfg.DataDir, "cache", "pdf-preview")
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	suffix := fmt.Sprintf("-r%d", pdfPreviewDPI)
	var keep []pdfCacheEntry
	var total int64
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(root, e.Name())
		info, err := os.Stat(filepath.Join(dir, "pages.txt"))
		if err != nil || !strings.HasSuffix(e.Name(), suffix) {
			// 旧格式/中断渲染的残留：直接删（pages.txt 缺失即视为不可用）
			if fi, serr := os.Stat(dir); serr == nil && now.Sub(fi.ModTime()) > time.Hour {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if now.Sub(info.ModTime()) > pdfCacheMaxAge {
			_ = os.RemoveAll(dir)
			continue
		}
		size := dirSize(dir)
		total += size
		keep = append(keep, pdfCacheEntry{dir: dir, size: size, atime: info.ModTime()})
	}
	if total <= pdfCacheMaxTotal {
		return
	}
	sort.Slice(keep, func(i, j int) bool { return keep[i].atime.Before(keep[j].atime) })
	for _, k := range keep {
		if total <= pdfCacheMaxTotal {
			break
		}
		if _, busy := pdfInflight.Load(strings.TrimSuffix(filepath.Base(k.dir), suffix)); busy {
			continue
		}
		if os.RemoveAll(k.dir) == nil {
			total -= k.size
		}
	}
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}

func (a *App) pdfCacheDir(hash string) string {
	return filepath.Join(a.Cfg.DataDir, "cache", "pdf-preview", fmt.Sprintf("%s-r%d", hash, pdfPreviewDPI))
}

func pdfPagePath(dir string, page int) string {
	return filepath.Join(dir, fmt.Sprintf("page-%d.png", page))
}

func (a *App) pdfPageCountCached(hash string) (int, bool) {
	dir := a.pdfCacheDir(hash)
	b, err := os.ReadFile(filepath.Join(dir, "pages.txt"))
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

func (a *App) lockPDFHash(hash string) func() {
	v, _ := pdfRenderMu.LoadOrStore(hash, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ensurePDFPages 渲染整份 PDF 的页面图到缓存（已存在则跳过）。返回页数。
func (a *App) ensurePDFPages(hash string) (int, error) {
	if n, ok := a.pdfPageCountCached(hash); ok {
		if _, err := os.Stat(pdfPagePath(a.pdfCacheDir(hash), 1)); err == nil {
			// 访问时刷新时间戳，供缓存清理按“最近访问”保留
			now := time.Now()
			pp := filepath.Join(a.pdfCacheDir(hash), "pages.txt")
			if fi, serr := os.Stat(pp); serr == nil && now.Sub(fi.ModTime()) > time.Hour {
				_ = os.Chtimes(pp, now, now)
			}
			return n, nil
		}
	}
	tool, err := findPDFToPPM()
	if err != nil {
		return 0, err
	}
	src, err := a.Store.SafeBlobPath(hash)
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(src)
	if err != nil {
		return 0, fmt.Errorf("pdf missing")
	}
	if st.Size() > pdfPreviewMaxBytes {
		return 0, fmt.Errorf("pdf too large for preview (>%dMB)", pdfPreviewMaxBytes>>20)
	}
	unlock := a.lockPDFHash(hash)
	defer unlock()
	if n, ok := a.pdfPageCountCached(hash); ok {
		if _, err := os.Stat(pdfPagePath(a.pdfCacheDir(hash), 1)); err == nil {
			return n, nil
		}
	}
	dir := a.pdfCacheDir(hash)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, err
	}
	prefix := filepath.Join(dir, "p")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, "-png", "-r", strconv.Itoa(pdfPreviewDPI), "-l", strconv.Itoa(pdfPreviewMaxPages), src, prefix)
	cmd.Env = append(os.Environ(), "LANG=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(dir)
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return 0, fmt.Errorf("pdf render failed: %s", msg)
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "p-*.png"))
	if len(entries) == 0 {
		_ = os.RemoveAll(dir)
		return 0, fmt.Errorf("pdf render produced no pages")
	}
	// pdftoppm 输出 p-1.png …；规范化成 page-N.png
	max := 0
	for _, e := range entries {
		base := filepath.Base(e)
		num := strings.TrimSuffix(strings.TrimPrefix(base, "p-"), ".png")
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 {
			continue
		}
		_ = os.Rename(e, pdfPagePath(dir, n))
		if n > max {
			max = n
		}
	}
	if max == 0 {
		_ = os.RemoveAll(dir)
		return 0, fmt.Errorf("pdf render produced no pages")
	}
	if err := os.WriteFile(filepath.Join(dir, "pages.txt"), []byte(strconv.Itoa(max)), 0o644); err != nil {
		return 0, err
	}
	return max, nil
}

func (a *App) readPDFPagePNG(hash string, page int) ([]byte, error) {
	if page < 1 || page > pdfPreviewMaxPages {
		return nil, fmt.Errorf("bad page")
	}
	n, err := a.ensurePDFPages(hash)
	if err != nil {
		return nil, err
	}
	if page > n {
		return nil, fmt.Errorf("page out of range")
	}
	return os.ReadFile(pdfPagePath(a.pdfCacheDir(hash), page))
}

// handlePDFPage：GET /api/v1/nodes/{id}/pdf/pages/{page}
// 返回预览用 PNG。若策略要求预览水印，则烧进图片（不只依赖前端 CSS）。
func (a *App) handlePDFPage(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	pageStr := chiURLParam(r, "page")
	page, err := strconv.Atoi(pageStr)
	if err != nil || page < 1 {
		writeErr(w, 400, "bad page")
		return
	}
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var hash, name string
	if err := a.Store.DB.QueryRow(`SELECT content_hash,name FROM nodes WHERE id=? AND status='active'`, id).Scan(&hash, &name); err != nil || hash == "" {
		writeErr(w, 404, "not found")
		return
	}
	if filetype.KindOf(name) != filetype.KindPDF {
		writeErr(w, 415, "not a pdf")
		return
	}
	pngData, err := a.readPDFPagePNG(hash, page)
	if err != nil {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "pdftoppm"), strings.Contains(msg, "FASTEDA_PDFTOPPM"):
			writeErr(w, 503, msg)
		case strings.Contains(msg, "too large"):
			writeErr(w, 413, msg)
		case strings.Contains(msg, "out of range"), strings.Contains(msg, "bad page"):
			writeErr(w, 404, "page not found")
		default:
			writeErr(w, 500, msg)
		}
		return
	}
	wm := a.watermarkForNode(c.TenantID, c.UserID, id)
	if wm.Enabled && wm.OnPreview && wm.Rendered != "" {
		// 服务端位图字体只含 ASCII：中文等字符去掉，空了就退回邮箱；完整文案由前端水印层显示。
		if stamped, ok := watermarkPNGBytes(pngData, bakeableWMText(wm.Rendered, c.Email), wm.style()); ok {
			pngData = stamped
			w.Header().Set("X-Fasteda-Watermarked", "1")
		}
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pngData)
}

func pdfPreviewUnavailableMessage(err error) string {
	if err == nil {
		return "PDF 预览暂不可用"
	}
	msg := err.Error()
	if strings.Contains(msg, "pdftoppm") || strings.Contains(msg, "FASTEDA_PDFTOPPM") {
		return "服务器未安装 PDF 预览组件（需要 poppler-utils 的 pdftoppm）。安装后无需 Docker，重启服务即可；也可设置环境变量 FASTEDA_PDFTOPPM 指向可执行文件。"
	}
	if strings.Contains(msg, "too large") {
		return "PDF 过大，无法在线预览（上限约 80MB）。请在允许下载时下载后查看。"
	}
	return "PDF 预览失败：" + msg
}

// bakeableWMText 取水印文案中可烧录的部分（有矢量字体时含中文）。
func bakeableWMText(rendered, fallback string) string {
	var b strings.Builder
	for _, r := range rendered {
		// 有矢量 CJK 字体时保留中文；否则只保留位图字体能画的 ASCII
		if r < 128 || (watermarkFont() != nil && r >= 0x80) {
			b.WriteRune(r)
		}
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if len(out) < 3 {
		out = fallback
	}
	if len(out) > 80 {
		out = out[:80]
	}
	return out
}
