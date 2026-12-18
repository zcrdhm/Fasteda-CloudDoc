package server

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// 同名上传策略（upload_sessions.conflict）：
//
//	""          拒绝（409 name_conflict，附带建议名）——默认，保持旧客户端行为
//	"overwrite" 覆盖：在原文件上追加一个新版本，旧版本保留在版本历史中
//	"rename"    自动重命名：保存时在同目录内选取 name_1.ext、name_2.ext …
const (
	conflictReject    = ""
	conflictOverwrite = "overwrite"
	conflictRename    = "rename"
)

// parseConflictMode 把请求中的 conflict / 旧版 overwrite 字段归一化。
func parseConflictMode(mode string, overwrite bool) (string, bool) {
	switch mode {
	case "":
		if overwrite {
			return conflictOverwrite, true
		}
		return conflictReject, true
	case "reject":
		if overwrite {
			return "", false
		}
		return conflictReject, true
	case conflictOverwrite, conflictRename:
		if overwrite && mode != conflictOverwrite {
			return "", false
		}
		return mode, true
	}
	return "", false
}

// numberedName 在扩展名前插入序号：aaa.doc → aaa_1.doc；README → README_1；.env → .env_1。
func numberedName(name string, n int) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if stem == "" { // 以点开头的无扩展名文件，如 .env
		stem, ext = name, ""
	}
	suffix := fmt.Sprintf("_%d", n)
	maxStem := 255 - len(suffix) - len(ext)
	if maxStem < 1 {
		// 扩展名本身过长（极端情况）：退化为不带扩展名的短名
		return fmt.Sprintf("file%s", suffix)
	}
	if len(stem) > maxStem {
		cut := maxStem
		for cut > 0 && !utf8.RuneStart(stem[cut]) {
			cut--
		}
		stem = stem[:cut]
	}
	return stem + suffix + ext
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

var errNameExhausted = errors.New("name exhausted")

// freeNodeName 返回 parentID 下未被占用（仅统计未删除项）的最小序号文件名。
func freeNodeName(q rowQuerier, parentID, name string) (string, error) {
	for n := 1; n <= 999; n++ {
		cand := numberedName(name, n)
		var one int
		err := q.QueryRow(`SELECT 1 FROM nodes WHERE parent_id=? AND name=? AND status='active'`, parentID, cand).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", errNameExhausted
}
