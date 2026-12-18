package server

import (
	"net/http"

	"github.com/fasteda/drive/internal/brand"
)

var brandMarkPNG = brand.PNG(192, true)

// handleBrandMark serves the Fasteda logo (with the capital D) for pages that live outside the SPA.
func handleBrandMark(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write(brandMarkPNG)
}
