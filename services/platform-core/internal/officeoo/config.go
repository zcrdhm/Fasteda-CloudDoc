package officeoo

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func DocumentType(filename string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	switch ext {
	case "xls", "xlsx", "csv", "ods":
		return "cell"
	case "ppt", "pptx", "odp":
		return "slide"
	default:
		return "word"
	}
}

func FileType(filename string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(filename), "."))
	if ext == "" {
		return "docx"
	}
	return ext
}

type EditorParams struct {
	Filename    string
	DocumentURL string // absolute URL DS can fetch
	CallbackURL string // absolute URL for save callback
	DocumentKey string
	UserID      string
	UserName    string
	Mode        string // edit | view
	Lang        string
}

func BuildConfig(p EditorParams) map[string]any {
	if p.Lang == "" {
		p.Lang = "zh-CN"
	}
	canEdit := p.Mode == "edit"
	return map[string]any{
		"documentType": DocumentType(p.Filename),
		"document": map[string]any{
			"fileType": FileType(p.Filename),
			"key":      p.DocumentKey,
			"title":    p.Filename,
			"url":      p.DocumentURL,
			"permissions": map[string]any{
				"edit":     canEdit,
				"download": true,
				"print":    true,
				"review":   canEdit,
				"comment":  canEdit,
			},
		},
		"editorConfig": map[string]any{
			"mode":          map[bool]string{true: "edit", false: "view"}[canEdit],
			"lang":          p.Lang,
			"callbackUrl":   p.CallbackURL,
			"user":          map[string]any{"id": p.UserID, "name": p.UserName},
			"customization": map[string]any{"forcesave": true, "autosave": true},
		},
		"height": "100%",
		"width":  "100%",
		"type":   "desktop",
	}
}

func SignConfig(secret string, cfg map[string]any) (string, error) {
	claims := jwt.MapClaims{}
	for k, v := range cfg {
		claims[k] = v
	}
	claims["exp"] = time.Now().Add(3 * time.Hour).Unix()
	claims["iat"] = time.Now().Unix()
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return t.SignedString([]byte(secret))
}

func VerifyToken(secret, token string) (jwt.MapClaims, error) {
	if secret == "" || token == "" {
		return nil, jwt.ErrTokenInvalidClaims
	}
	parsed, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, jwt.ErrTokenSignatureInvalid
		}
		return []byte(secret), nil
	})
	if err != nil || !parsed.Valid {
		return nil, jwt.ErrTokenSignatureInvalid
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return nil, jwt.ErrTokenInvalidClaims
	}
	return claims, nil
}
