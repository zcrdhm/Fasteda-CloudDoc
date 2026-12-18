package server_test

import (
	"fmt"
	"testing"
)

func TestUserListsPaginationAndFilters(t *testing.T) {
	_, srv, cfg := newTestApp(t, nil)
	base := srv.URL
	_, lg, _ := doJSON(t, "POST", base+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)

	// Create 25 local users (plus admin = 26 users total)
	userIDs := make([]string, 0, 25)
	for i := 1; i <= 25; i++ {
		email := fmt.Sprintf("u%02d@test.local", i)
		name := fmt.Sprintf("用户%02d", i)
		if i%5 == 0 {
			name = fmt.Sprintf("研发_%02d", i)
		}
		code, out, _ := doJSON(t, "POST", base+"/api/v1/admin/users", adm, map[string]any{
			"email": email, "display_name": name, "password": "UserPass123!",
		})
		if code >= 300 {
			t.Fatalf("create user %d: %d %v", i, code, out)
		}
		uid, _ := out["id"].(string)
		if uid == "" {
			uid, _ = out["user_id"].(string)
		}
		userIDs = append(userIDs, uid)
	}
	// Disable 3 users
	for _, idx := range []int{0, 1, 2} {
		code, _, _ := doJSON(t, "PATCH", base+"/api/v1/admin/users/"+userIDs[idx], adm, map[string]any{"disabled": true})
		if code != 200 {
			t.Fatalf("disable user %d: %d", idx, code)
		}
	}

	// Create a mock AD connector and import 6 directory accounts
	code, conn, _ := doJSON(t, "POST", base+"/api/v1/directory-connectors", adm, map[string]any{
		"type": "windows_ad", "host": "mock-ad.local", "port": 636, "use_tls": true, "base_dn": "dc=test,dc=local",
	})
	if code >= 300 {
		t.Fatalf("create connector: %d %v", code, conn)
	}
	cid := conn["id"].(string)
	csv := ""
	for i := 1; i <= 6; i++ {
		csv += fmt.Sprintf("aduser%02d,AD用户%02d,aduser%02d@corp.local,工程部\n", i, i, i)
	}
	code, _, _ = doJSON(t, "POST", base+"/api/v1/directory-connectors/"+cid+"/import", adm, map[string]any{"csv": csv})
	if code >= 300 {
		t.Fatalf("import dir users: %d", code)
	}

	// 1. Admin users: legacy unpaginated returns all (1 admin + 25 local + 6 AD = 32)
	code, d, _ := doJSON(t, "GET", base+"/api/v1/admin/users", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 32 || len(d["items"].([]any)) != 32 {
		t.Fatalf("unpaginated admin users: code=%d total=%v len=%d", code, d["total"], len(d["items"].([]any)))
	}

	// Paginated page 1 & page 4 (page_size=10 -> 4 pages: 10, 10, 10, 2)
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?page=1&page_size=10", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 32 || int(d["total_pages"].(float64)) != 4 || len(d["items"].([]any)) != 10 {
		t.Fatalf("admin users p1: %v", d)
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?page=4&page_size=10", adm, nil)
	if code != 200 || len(d["items"].([]any)) != 2 {
		t.Fatalf("admin users p4: len=%d", len(d["items"].([]any)))
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?page=5&page_size=10", adm, nil)
	if code != 200 || len(d["items"].([]any)) != 0 {
		t.Fatalf("admin users p5 should be empty: len=%d", len(d["items"].([]any)))
	}

	// Filters: status=disabled -> 3, source=ad -> 6, source=local -> 26, q=研发_ (literal underscore!) -> 5
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?status=disabled&page=1&page_size=10", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 3 || int(d["total_all"].(float64)) != 32 {
		t.Fatalf("disabled filter: %v", d)
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?source=ad&page=1&page_size=4", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 6 || int(d["total_pages"].(float64)) != 2 || len(d["items"].([]any)) != 4 {
		t.Fatalf("source=ad filter: %v", d)
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?source=local&page=1&page_size=10", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 26 {
		t.Fatalf("source=local filter: total=%v", d["total"])
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/users?q=%E7%A0%94%E5%8F%91_&page=1&page_size=10", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 5 {
		t.Fatalf("q=研发_ filter: total=%v", d["total"])
	}

	// 2. Workspace members pagination + filtering
	code, ws, _ := doJSON(t, "POST", base+"/api/v1/workspaces", adm, map[string]any{
		"name": "分页空间", "kind": "team",
	})
	if code >= 300 {
		t.Fatalf("create ws: %d %v", code, ws)
	}
	wsID := ws["id"].(string)
	// Add 15 members: 10 viewers, 5 editors
	for i := 0; i < 15; i++ {
		role := "viewer"
		if i < 5 {
			role = "editor"
		}
		code, _, _ = doJSON(t, "POST", base+"/api/v1/workspaces/"+wsID+"/members", adm, map[string]any{
			"user_id": userIDs[i], "role": role,
		})
		if code != 200 {
			t.Fatalf("add member %d: %d", i, code)
		}
	}
	// Total = 16 (1 owner + 5 editor + 10 viewer)
	code, d, _ = doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members?page=1&page_size=6", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 16 || int(d["total_all"].(float64)) != 16 || int(d["total_pages"].(float64)) != 3 || len(d["items"].([]any)) != 6 {
		t.Fatalf("ws members p1: %v", d)
	}
	// First item should be owner
	first := d["items"].([]any)[0].(map[string]any)
	if first["role"] != "owner" {
		t.Fatalf("expected owner first, got %v", first["role"])
	}
	// Filter by role=editor
	code, d, _ = doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members?role=editor&page=1&page_size=3", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 5 || int(d["total_all"].(float64)) != 16 || int(d["total_pages"].(float64)) != 2 || len(d["items"].([]any)) != 3 {
		t.Fatalf("ws members role=editor: %v", d)
	}
	// Filter by q=u05
	code, d, _ = doJSON(t, "GET", base+"/api/v1/workspaces/"+wsID+"/members?q=u05&page=1&page_size=10", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 1 {
		t.Fatalf("ws members q=u05: total=%v", d["total"])
	}

	// 3. Directory accounts pagination + stats preserved across pages
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/directory-accounts?page=1&page_size=4", adm, nil)
	if code != 200 || int(d["total"].(float64)) != 6 || int(d["total_pages"].(float64)) != 2 || len(d["items"].([]any)) != 4 {
		t.Fatalf("dir accounts p1: %v", d)
	}
	st := d["stats"].(map[string]any)
	if int(st["total"].(float64)) != 6 || int(st["active"].(float64)) != 6 {
		t.Fatalf("dir accounts stats should reflect full set: %v", st)
	}
	code, d, _ = doJSON(t, "GET", base+"/api/v1/admin/directory-accounts?page=2&page_size=4", adm, nil)
	if code != 200 || len(d["items"].([]any)) != 2 {
		t.Fatalf("dir accounts p2: len=%d", len(d["items"].([]any)))
	}
}
