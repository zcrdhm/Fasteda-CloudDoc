package server

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/fasteda/drive/internal/authutil"
	"github.com/fasteda/drive/internal/store"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"
)

func isSpreadsheetName(name string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	switch ext {
	case "xlsx", "xls", "csv", "ods":
		return true
	default:
		return false
	}
}

func (a *App) handleSheetGet(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermView) {
		writeErr(w, 403, "forbidden")
		return
	}
	var hash, name, typ string
	if err := a.Store.DB.QueryRow(`SELECT content_hash,name,type FROM nodes WHERE id=? AND status='active'`, id).Scan(&hash, &name, &typ); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if typ != "file" || !isSpreadsheetName(name) {
		writeErr(w, 415, "unsupported media type: not a spreadsheet")
		return
	}

	const minR, minC = 30, 12
	emptyGrid := func() [][]string {
		out := make([][]string, minR)
		for i := range out {
			out[i] = make([]string, minC)
		}
		return out
	}

	sheets := []string{"Sheet1"}
	sheet := r.URL.Query().Get("sheet")
	rows := emptyGrid()

	if store.IsValidBlobHash(hash) {
		if f, err := excelize.OpenFile(a.Store.BlobPath(hash)); err == nil {
			defer f.Close()
			if list := f.GetSheetList(); len(list) > 0 {
				sheets = list
				if sheet == "" {
					sheet = sheets[0]
				}
				if got, err := f.GetRows(sheet); err == nil {
					for len(got) < minR {
						got = append(got, []string{})
					}
					out := make([][]string, len(got))
					for i, row := range got {
						width := minC
						if len(row) > width {
							width = len(row)
						}
						cell := make([]string, width)
						copy(cell, row)
						out[i] = cell
					}
					rows = out
				}
			}
		}
	}
	if sheet == "" {
		sheet = sheets[0]
	}

	writeJSON(w, 200, map[string]any{
		"name": name, "sheet": sheet, "sheets": sheets, "rows": rows,
		"can_edit": perm.Allows(PermEdit),
	})
}

func (a *App) handleSheetPut(w http.ResponseWriter, r *http.Request) {
	c := claims(r)
	id := chiURLParam(r, "id")
	perm, _, err := a.effectivePerm(c.TenantID, c.UserID, id, a.shareCtx(c))
	if err != nil || !perm.Allows(PermEdit) {
		writeErr(w, 403, "forbidden")
		return
	}
	var req struct {
		Sheet string     `json:"sheet"`
		Rows  [][]string `json:"rows"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Rows) == 0 {
		writeErr(w, 400, "invalid body")
		return
	}
	var name, tenantID, wsID, typ string
	var oldSize int64
	if err := a.Store.DB.QueryRow(`SELECT name,tenant_id,workspace_id,type,size FROM nodes WHERE id=? AND status='active'`, id).Scan(&name, &tenantID, &wsID, &typ, &oldSize); err != nil {
		writeErr(w, 404, "not found")
		return
	}
	if typ != "file" || !isSpreadsheetName(name) {
		writeErr(w, 415, "unsupported media type: not a spreadsheet")
		return
	}

	sheet := req.Sheet
	if sheet == "" {
		sheet = "Sheet1"
	}

	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	defaultName := f.GetSheetName(0)
	if defaultName != sheet {
		_ = f.SetSheetName(defaultName, sheet)
	}
	for rIdx, row := range req.Rows {
		for cIdx, val := range row {
			cell, _ := excelize.CoordinatesToCellName(cIdx+1, rIdx+1)
			_ = f.SetCellValue(sheet, cell, val)
		}
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		writeErr(w, 500, "encode error")
		return
	}
	data := buf.Bytes()
	delta := int64(len(data)) - oldSize
	if delta > 0 && wsID != "" {
		var limit, used, reserved int64
		if err := a.Store.DB.QueryRow(`SELECT limit_bytes,used_bytes,reserved_bytes FROM quotas WHERE workspace_id=?`, wsID).Scan(&limit, &used, &reserved); err == nil {
			if used+reserved+delta > limit {
				writeErr(w, 403, "quota exceeded")
				return
			}
		}
	}
	newHash := authutil.HashBytes(data)
	if err := a.Store.WriteBlob(a.Store.WorkspaceStorage(wsID), newHash, data); err != nil {
		log.Printf("storage write failed: %v", err)
		writeErr(w, 500, "storage error")
		return
	}
	var maxVer int
	_ = a.Store.DB.QueryRow(`SELECT COALESCE(MAX(version_no),0) FROM revisions WHERE node_id=?`, id).Scan(&maxVer)
	revID := uuid.NewString()
	now := store.Now()
	tx, _ := a.Store.DB.Begin()
	defer tx.Rollback()
	_, _ = tx.Exec(`INSERT INTO revisions(id,tenant_id,node_id,blob_key,version_no,editor_id,message,source,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, revID, tenantID, id, newHash, maxVer+1, c.UserID, "sheet save", "web_office", now)
	_, _ = tx.Exec(`UPDATE nodes SET current_revision_id=?, content_hash=?, size=?, updated_at=?, updated_by=? WHERE id=?`,
		revID, newHash, len(data), now, c.UserID, id)
	if wsID != "" && delta != 0 {
		_, _ = tx.Exec(`UPDATE quotas SET used_bytes=MAX(0, used_bytes+?) WHERE workspace_id=? AND tenant_id=?`, delta, wsID, tenantID)
	}
	_ = tx.Commit()
	a.audit(tenantID, c.UserID, "office.save", "node", id, revID)
	writeJSON(w, 200, map[string]any{"revision_id": revID, "size": len(data)})
}
