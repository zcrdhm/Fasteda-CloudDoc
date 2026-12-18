package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func (a *App) signBlobURL(hash, filename string, ttl time.Duration) string {
	return a.signBlobURLWithWM(hash, filename, "", "", ttl)
}

// signBlobURLWithWM 签发下载链接；wmText 非空时服务端把水印烧进图片，wmStyle 为水印样式（wmStyle.String()）。
func (a *App) signBlobURLWithWM(hash, filename, wmText, wmStyle string, ttl time.Duration) string {
	exp := time.Now().Add(ttl).Unix()
	if wmText == "" {
		wmStyle = ""
	}
	sig := a.blobSigWM(hash, filename, exp, wmText, wmStyle)
	q := url.Values{}
	q.Set("name", filename)
	q.Set("exp", strconv.FormatInt(exp, 10))
	if wmText != "" {
		q.Set("wm", wmText)
		q.Set("wms", wmStyle)
	}
	q.Set("sig", sig)
	return "/api/v1/blobs/" + url.PathEscape(hash) + "?" + q.Encode()
}

func (a *App) blobSigWM(hash, filename string, exp int64, wmText, wmStyle string) string {
	msg := fmt.Sprintf("%s|%s|%d|%s|%s", hash, filename, exp, wmText, wmStyle)
	mac := hmac.New(sha256.New, []byte(a.Cfg.JWTSecret))
	mac.Write([]byte(msg))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *App) verifyBlobRequestWM(r *http.Request, hash string) (filename, wmText, wmStyle string, ok bool) {
	filename = r.URL.Query().Get("name")
	wmText = r.URL.Query().Get("wm")
	wmStyle = r.URL.Query().Get("wms")
	expStr := r.URL.Query().Get("exp")
	sig := r.URL.Query().Get("sig")
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", "", "", false
	}
	want := a.blobSigWM(hash, filename, exp, wmText, wmStyle)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return "", "", "", false
	}
	return filename, wmText, wmStyle, true
}
