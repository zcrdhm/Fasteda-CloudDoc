package server_test

import (
	"testing"

	"github.com/fasteda/drive/internal/config"
)

func TestDirectoryAccountManagement(t *testing.T) {
	_, srv, cfg := newTestApp(t, func(c *config.Config) { c.MockDirectoryEnable = true; c.MockDirectoryPassword = "AdPass123!" })
	code, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	if code != 200 {
		t.Fatalf("admin login: %d %v", code, lg)
	}
	adm := lg["token"].(string)

	code, conn, _ := doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors", adm, map[string]any{
		"type": "windows_ad", "host": "mock-ad.local", "missing_policy": "disable",
	})
	if code != 201 {
		t.Fatalf("create connector: %d %v", code, conn)
	}
	cid := conn["id"].(string)

	// an account the directory no longer knows (e.g. left the company)
	code, imp, _ := doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors/"+cid+"/import", adm, map[string]any{"csv": "ad.gone,离职员工,gone@corp.local,研发部"})
	if code != 200 {
		t.Fatalf("import: %d %v", code, imp)
	}
	code, sync1, _ := doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors/"+cid+"/sync", adm, map[string]any{})
	if code != 200 || sync1["missing"].(float64) != 1 || sync1["disabled"].(float64) != 1 {
		t.Fatalf("sync should flag and auto-disable the vanished account: %d %v", code, sync1)
	}

	list := func(q string) (map[string]any, []any) {
		code, out, _ := doJSON(t, "GET", srv.URL+"/api/v1/admin/directory-accounts"+q, adm, nil)
		if code != 200 {
			t.Fatalf("list %s: %d %v", q, code, out)
		}
		return out, out["items"].([]any)
	}
	out, items := list("")
	st := out["stats"].(map[string]any)
	if len(items) != 4 || st["total"].(float64) != 4 || st["missing"].(float64) != 1 || st["disabled"].(float64) != 1 {
		t.Fatalf("unexpected list/stats: %v", out)
	}
	if _, miss := list("?status=missing"); len(miss) != 1 || miss[0].(map[string]any)["directory_username"] != "ad.gone" {
		t.Fatalf("missing filter wrong: %v", miss)
	}
	if _, f := list("?q=%E5%BC%A0%E4%BC%9F"); len(f) != 1 { // 张伟
		t.Fatalf("search by display name wrong: %v", f)
	}
	ids := map[string]string{}
	for _, it := range items {
		m := it.(map[string]any)
		ids[m["directory_username"].(string)] = m["user_id"].(string)
	}

	// disabling blocks directory login immediately (including the JIT path); enabling restores it
	dirLogin := func() int {
		c, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login/directory", "", map[string]any{"connector_id": cid, "username": "ad.user", "password": "AdPass123!"})
		return c
	}
	if c := dirLogin(); c != 200 {
		t.Fatalf("directory login should work: %d", c)
	}
	batch := func(body map[string]any) map[string]any {
		code, out, _ := doJSON(t, "POST", srv.URL+"/api/v1/admin/directory-accounts/batch", adm, body)
		if code != 200 {
			t.Fatalf("batch %v: %d %v", body, code, out)
		}
		return out
	}
	batch(map[string]any{"action": "disable", "user_ids": []string{ids["ad.user"]}})
	if c := dirLogin(); c != 403 {
		t.Fatalf("disabled directory account must not log in, got %d", c)
	}
	batch(map[string]any{"action": "enable", "user_ids": []string{ids["ad.user"]}})
	if c := dirLogin(); c != 200 {
		t.Fatalf("re-enabled account should log in, got %d", c)
	}

	// quota, and a non-directory user is refused
	batch(map[string]any{"action": "set_quota", "limit_gb": 2, "user_ids": []string{ids["ad.pm"]}})
	_, items = list("?q=ad.pm")
	if lim := items[0].(map[string]any)["limit_bytes"].(float64); lim != 2*(1<<30) {
		t.Fatalf("quota not applied: %v", lim)
	}
	out = batch(map[string]any{"action": "disable", "user_ids": []string{lg["user_id"].(string)}})
	if out["updated"].(float64) != 0 || len(out["skipped"].([]any)) != 1 {
		t.Fatalf("local admin must not be manageable here: %v", out)
	}

	// unbind keeps the user but removes the directory link
	batch(map[string]any{"action": "unbind", "user_ids": []string{ids["ad.hr"]}})
	if _, items = list(""); len(items) != 3 {
		t.Fatalf("unbind did not remove the account from the directory list: %d", len(items))
	}

	// a regular (directory) user cannot use the admin endpoints
	_, dl, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login/directory", "", map[string]any{"connector_id": cid, "username": "ad.user", "password": "AdPass123!"})
	if code, _, _ := doJSON(t, "GET", srv.URL+"/api/v1/admin/directory-accounts", dl["token"].(string), nil); code != 403 {
		t.Fatalf("non-admin should get 403, got %d", code)
	}

	// connectors report their account counts and policy
	_, cl, _ := doJSON(t, "GET", srv.URL+"/api/v1/directory-connectors", adm, nil)
	var c0 map[string]any
	for _, it := range cl["items"].([]any) {
		if m := it.(map[string]any); m["id"] == cid {
			c0 = m
		}
	}
	if c0["missing_policy"] != "disable" || c0["account_count"].(float64) != 3 {
		t.Fatalf("connector list missing policy/count: %v", c0)
	}

	// deleting the connector also removes directory-provisioned users (not the local admin)
	code, del, _ := doJSON(t, "DELETE", srv.URL+"/api/v1/directory-connectors/"+cid, adm, nil)
	if code != 200 {
		t.Fatalf("delete connector: %d %v", code, del)
	}
	if del["deleted_users"].(float64) != 3 {
		t.Fatalf("expected 3 directory users deleted, got %v", del)
	}
	if _, items = list(""); len(items) != 0 {
		t.Fatalf("directory accounts should be empty after connector delete: %v", items)
	}
	if code, _, _ = doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword}); code != 200 {
		t.Fatalf("admin must still log in after connector delete: %d", code)
	}
}

func TestDirectoryAccountReappearsAndIsReenabled(t *testing.T) {
	app, srv, cfg := newTestApp(t, func(c *config.Config) { c.MockDirectoryEnable = true; c.MockDirectoryPassword = "AdPass123!" })
	_, lg, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login", "", map[string]any{"email": cfg.AdminEmail, "password": cfg.AdminPassword})
	adm := lg["token"].(string)
	_, conn, _ := doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors", adm, map[string]any{"type": "windows_ad", "host": "mock-ad.local"})
	cid := conn["id"].(string)
	doJSON(t, "POST", srv.URL+"/api/v1/directory-connectors/"+cid+"/sync", adm, map[string]any{})

	login := func() int {
		c, _, _ := doJSON(t, "POST", srv.URL+"/api/v1/auth/login/directory", "", map[string]any{"connector_id": cid, "username": "ad.user", "password": "AdPass123!"})
		return c
	}
	// the account was auto-disabled earlier because it vanished from the directory
	db := app.Store.DB
	if _, err := db.Exec(`UPDATE directory_bindings SET status='missing',auto_disabled=1 WHERE directory_username='ad.user' OR directory_subject='ad.user'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE users SET disabled=1 WHERE id IN (SELECT user_id FROM directory_bindings WHERE auto_disabled=1)`); err != nil {
		t.Fatal(err)
	}
	if c := login(); c != 200 {
		t.Fatalf("an auto-disabled account that authenticates in the directory again must be restored, got %d", c)
	}
	_, out, _ := doJSON(t, "GET", srv.URL+"/api/v1/admin/directory-accounts?status=active&q=ad.user", adm, nil)
	if len(out["items"].([]any)) != 1 {
		t.Fatalf("account should be active again: %v", out)
	}
}
