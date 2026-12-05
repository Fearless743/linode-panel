package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"linode-panel/internal/linode"
	"linode-panel/internal/store"
)

// TestSelfHealStoreModes 验证统一配置保存与读取。
func TestSelfHealStoreModes(t *testing.T) {
	st, err := openTestStore(t)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser("alice", "alice123", 1); err != nil {
		t.Fatal(err)
	}
	tok, err := st.AddToken(aliceID, "acc", "pat")
	if err != nil {
		t.Fatal(err)
	}

	cfg := store.SelfHeal{
		TokenID: tok.ID, UserID: aliceID, Mode: store.SelfHealRebuild, Enabled: true,
		Port: 443, Threshold: 5, IntervalSec: 600, Script: "echo hi",
	}
	if err := st.SetSelfHeal(cfg, "secret"); err != nil {
		t.Fatalf("SetSelfHeal(rebuild): %v", err)
	}
	got := st.SelfHealOf(tok.ID)
	if got.Mode != store.SelfHealRebuild || !got.Enabled || got.Port != 443 ||
		got.Threshold != 5 || got.IntervalSec != 600 || got.Script != "echo hi" || !got.HasRootPass {
		t.Fatalf("rebuild view = %+v", got)
	}
	if all := st.SelfHeals(); len(all) != 1 || all[0].Mode != store.SelfHealRebuild {
		t.Fatalf("SelfHeals = %+v", all)
	}

	if err := st.DeleteSelfHeal(tok.ID); err != nil {
		t.Fatal(err)
	}
	if got := st.SelfHealOf(tok.ID); got.Mode != store.SelfHealOff || got.Enabled {
		t.Fatalf("after delete = %+v", got)
	}
	if all := st.SelfHeals(); len(all) != 0 {
		t.Fatalf("after delete SelfHeals = %+v", all)
	}
}

// TestSelfHealAPI 验证统一配置接口可保存/读取/关闭，并只列出当前用户的配置。
func TestSelfHealAPI(t *testing.T) {
	srv := testServer(t, &fakeAPI{})
	addAliceToken(t, srv, "acc", "pat")
	cookie := loginAlice(t, srv)
	tok := srv.Store.TokensOf(aliceID)[0]
	path := "/api/account/self-heal/" + strconv.Itoa(tok.ID)

	body := `{"mode":"rebuild","enabled":true,"port":443,"threshold":4,"interval_seconds":600,"script":"echo hi","root_password":"secret"}`
	rr := authedPut(t, srv, cookie, path, body)
	wantStatus(t, rr, http.StatusOK)
	var cfg store.SelfHeal
	decodeJSON(t, rr, &cfg)
	if cfg.Mode != store.SelfHealRebuild || cfg.Port != 443 || cfg.Threshold != 4 || !cfg.HasRootPass {
		t.Fatalf("put response = %+v", cfg)
	}

	rr = authedGet(t, srv, cookie, path)
	wantStatus(t, rr, http.StatusOK)
	decodeJSON(t, rr, &cfg)
	if cfg.Mode != store.SelfHealRebuild || cfg.Script != "echo hi" {
		t.Fatalf("get response = %+v", cfg)
	}

	rr = authedGet(t, srv, cookie, "/api/account/self-heal")
	wantStatus(t, rr, http.StatusOK)
	var list struct {
		SelfHeal []store.SelfHeal `json:"self_heal"`
	}
	decodeJSON(t, rr, &list)
	if len(list.SelfHeal) != 1 || list.SelfHeal[0].TokenID != tok.ID {
		t.Fatalf("list = %+v", list)
	}

	rr = authedDelete(t, srv, cookie, path)
	wantStatus(t, rr, http.StatusOK)
	cfg = srv.Store.SelfHealOf(tok.ID)
	if cfg.Mode != store.SelfHealOff {
		t.Fatalf("after delete = %+v", cfg)
	}
}

// TestSelfHealRebuildCheckUsesAccountPort 验证自动换 IP 模式使用账号端口。
func TestSelfHealRebuildCheckUsesAccountPort(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/linode/instances/10" {
			_, _ = w.Write([]byte(`{"id":10,"status":"running","ipv4":["1.2.3.4"]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"reason":"not found"}]}`))
	}))
	defer ts.Close()

	srv, _ := newSelfHealServer(t)
	srv.APIBase = ts.URL
	tok := srv.Store.TokensOf(aliceID)[0]
	if err := srv.Store.CacheInstances(tok.ID, []linode.Instance{{ID: 10, Label: "web"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.SetSelfHeal(store.SelfHeal{
		TokenID: tok.ID, UserID: aliceID, Mode: store.SelfHealRebuild, Enabled: true,
		Port: 8443, Threshold: 3, IntervalSec: 60,
	}, ""); err != nil {
		t.Fatalf("SetSelfHeal: %v", err)
	}
	cfg := srv.Store.SelfHealOf(tok.ID)
	if cfg.Port != 8443 || len(cfg.Instances) != 1 {
		t.Fatalf("account config = %+v, want port 8443 with one instance", cfg)
	}
	gotPort := 0
	m := &SelfHealMonitor{srv: srv, log: slog.New(slog.DiscardHandler)}
	m.checkFn = func(_ context.Context, _ string, port int) blockCheckResult {
		gotPort = port
		return blockCheckResult{detail: "ok"}
	}
	m.checkInstance(context.Background(), cfg, cfg.Instances[0])
	if gotPort != 8443 {
		t.Fatalf("probed port = %d, want configured account port 8443", gotPort)
	}
}

// TestSelfHealMonitorWiresCheckFn 回归：生产路径（StartSelfHealMonitor → NewSelfHealMonitor）
// 创建的监测器必须已接线 checkFn，否则 checkInstance 首次探测即空指针 panic。
func TestSelfHealMonitorWiresCheckFn(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/linode/instances/10" {
			_, _ = w.Write([]byte(`{"id":10,"status":"running","ipv4":["1.2.3.4"]}`))
			return
		}
		if r.URL.Path == "/ipcheck" {
			_, _ = w.Write([]byte(`{"code":1,"message":"ok","data":{"ping":true,"tcp":true}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errors":[{"reason":"not found"}]}`))
	}))
	defer ts.Close()

	srv, _ := newSelfHealServer(t)
	srv.APIBase = ts.URL
	tok := srv.Store.TokensOf(aliceID)[0]
	if err := srv.Store.CacheInstances(tok.ID, []linode.Instance{{ID: 10, Label: "web"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.SetSelfHeal(store.SelfHeal{
		TokenID: tok.ID, UserID: aliceID, Mode: store.SelfHealRebuild, Enabled: true,
		Port: 22, Threshold: 3, IntervalSec: 60,
	}, ""); err != nil {
		t.Fatalf("SetSelfHeal: %v", err)
	}

	m := NewSelfHealMonitor(srv, ts.URL+"/ipcheck", time.Minute,
		slog.New(slog.DiscardHandler), &http.Client{Timeout: 5 * time.Second})
	m.tickOnce(context.Background()) // 修复前：checkFn 为 nil，此处 panic

	st := srv.Store.SelfHealOf(tok.ID)
	if st.Instances[0].LastStatus != "ok" {
		t.Fatalf("实例状态 = %q, want ok（探测应经接线后的 checkFn 完成）", st.Instances[0].LastStatus)
	}
}
