package server

import (
	"net/http"
	"strconv"
	"strings"
)

// parsePagination reads optional ?page=&page_size= query parameters.
// When neither is provided, enabled is false so legacy callers receive the full list.
func parsePagination(r *http.Request) (page, pageSize int, enabled bool) {
	q := r.URL.Query()
	ps := strings.TrimSpace(q.Get("page"))
	ss := strings.TrimSpace(q.Get("page_size"))
	if ps == "" && ss == "" {
		return 1, 0, false
	}
	page, _ = strconv.Atoi(ps)
	if page < 1 {
		page = 1
	}
	pageSize, _ = strconv.Atoi(ss)
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}
	return page, pageSize, true
}

func paginateSlice[T any](items []T, page, pageSize int, enabled bool) (paged []T, total, totalPages, outPageSize int) {
	total = len(items)
	if !enabled {
		if items == nil {
			items = []T{}
		}
		totalPages = 1
		if total == 0 {
			totalPages = 0
		}
		return items, total, totalPages, total
	}
	totalPages = (total + pageSize - 1) / pageSize
	start := (page - 1) * pageSize
	if start >= total {
		return []T{}, total, totalPages, pageSize
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return items[start:end], total, totalPages, pageSize
}

func likePattern(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(strings.ToLower(q)) + "%"
}
