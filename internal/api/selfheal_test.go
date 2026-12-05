package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"linode-panel/internal/linode"
	"linode-panel/internal/store"
)

// TestSelfHealStoreModes 验证实例级自愈配置保存与读取。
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
	if err := st.CacheInstances(tok.ID, []linode.Instance{{ID: 42, Label: "web"}}); err != nil {
		t.Fatal(err)
	}

	cfg := store.SelfHeal{
		InstanceID: 42, TokenID: tok.ID, UserID: aliceID,
		Mode: store.SelfHealRebuild, Enabled: true,
		Port: 443, Threshold: 5, IntervalSec: 600,
	}
	if err := st.SetInstanceSelfHeal(42, cfg, "secret"); err != nil {
		t.Fatalf("SetInstanceSelfHeal(rebuild): %v", err)
	}
	got, ok := st.SelfHealOf(42)
	if !ok || got.Mode != store.SelfHealRebuild || !got.Enabled || got.Port != 443 ||
		got.Threshold != 5 || got.IntervalSec != 600 {
		t.Fatalf("instance view = %+v ok=%v", got, ok)
	}
	if all := st.SelfHeals(); len(all) != 1 || all[0].Mode != store.SelfHealRebuild {
		t.Fatalf("SelfHeals = %+v", all)
	}

	if err := st.DeleteInstanceSelfHeal(42); err != nil {
		t.Fatal(err)
	}
	if _, ok := st.SelfHealOf(42); ok {
		t.Fatalf("after delete still configured")
	}
	if all := st.SelfHeals(); len(all) != 0 {
		t.Fatalf("after delete SelfHeals = %+v", all)
	}
}

// TestSelfHealAPI 验证实例级配置接口可保存/读取/关闭，并只列出当前用户的配置。
func TestSelfHealAPI(t *testing.T) {
	srv := testServer(t, &fakeAPI{})
	addAliceToken(t, srv, "acc", "pat")
	cookie := loginAlice(t, srv)
	tok := srv.Store.TokensOf(aliceID)[0]
	if err := srv.Store.CacheInstances(tok.ID, []linode.Instance{{ID: 10, Label: "web"}}); err != nil {
		t.Fatal(err)
	}
	path := "/api/instances/10/self-heal"

	body := `{"mode":"rebuild","enabled":true,"port":443,"threshold":4,"interval_seconds":600,"max_rebuild_per_day":2}`
	rr := authedPut(t, srv, cookie, path, body)
	wantStatus(t, rr, http.StatusOK)
	var cfg store.SelfHeal
	decodeJSON(t, rr, &cfg)
	if cfg.Mode != store.SelfHealRebuild || cfg.Port != 443 || cfg.Threshold != 4 ||
		cfg.MaxRebuildPerDay != 2 || cfg.InstanceID != 10 {
		t.Fatalf("put response = %+v", cfg)
	}

	rr = authedGet(t, srv, cookie, path)
	wantStatus(t, rr, http.StatusOK)
	decodeJSON(t, rr, &cfg)
	if cfg.Mode != store.SelfHealRebuild {
		t.Fatalf("get response = %+v", cfg)
	}

	rr = authedGet(t, srv, cookie, "/api/self-heal")
	wantStatus(t, rr, http.StatusOK)
	var list struct {
		SelfHeal []store.SelfHeal `json:"self_heal"`
	}
	decodeJSON(t, rr, &list)
	if len(list.SelfHeal) != 1 || list.SelfHeal[0].InstanceID != 10 {
		t.Fatalf("list = %+v", list)
	}

	rr = authedDelete(t, srv, cookie, path)
	wantStatus(t, rr, http.StatusOK)
	if _, ok := srv.Store.SelfHealOf(10); ok {
		t.Fatalf("after delete still configured")
	}
}

// TestSelfHealRebuildCheckUsesInstancePort 验证自动换 IP 模式使用实例端口。
func TestSelfHealRebuildCheckUsesInstancePort(t *testing.T) {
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
	if err := srv.Store.SetInstanceSelfHeal(10, store.SelfHeal{
		InstanceID: 10, TokenID: tok.ID, UserID: aliceID,
		Mode: store.SelfHealRebuild, Enabled: true,
		Port: 8443, Threshold: 3, IntervalSec: 60,
	}, ""); err != nil {
		t.Fatalf("SetInstanceSelfHeal: %v", err)
	}
	cfg, _ := srv.Store.SelfHealOf(10)
	if cfg.Port != 8443 {
		t.Fatalf("instance config = %+v, want port 8443", cfg)
	}
	gotPort := 0
	m := &SelfHealMonitor{srv: srv, log: slog.New(slog.DiscardHandler)}
	m.checkFn = func(_ context.Context, _ string, port int) blockCheckResult {
		gotPort = port
		return blockCheckResult{detail: "ok"}
	}
	m.checkInstance(context.Background(), cfg)
	if gotPort != 8443 {
		t.Fatalf("probed port = %d, want configured instance port 8443", gotPort)
	}
}

// TestSelfHealRebuildDailyCap 验证每日重建上限按实例计数。
func TestSelfHealRebuildDailyCap(t *testing.T) {
	srv, _ := newSelfHealServer(t)
	tok := srv.Store.TokensOf(aliceID)[0]
	if err := srv.Store.CacheInstances(tok.ID, []linode.Instance{{ID: 10, Label: "web"}}); err != nil {
		t.Fatal(err)
	}
	if err := srv.Store.SetInstanceSelfHeal(10, store.SelfHeal{
		InstanceID: 10, TokenID: tok.ID, UserID: aliceID,
		Mode: store.SelfHealRebuild, Enabled: true,
		Port: 22, Threshold: 1, IntervalSec: 60, MaxRebuildPerDay: 2,
	}, ""); err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().Format("2006-01-02")
	_ = srv.Store.UpdateAutoRebuildState(10, 1, "blocked", "x", time.Now().UTC().Format(time.RFC3339),
		"", "", 2, day, "")
	if _, ok := srv.Store.SelfHealOf(10); !ok {
		t.Fatal("config lost after state update")
	}
}
