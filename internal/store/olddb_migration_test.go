package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// oldSchema 是「双机移除 + 每日上限」之前的旧库形状：account_config 没有
// heal_mode / max_rebuild_per_day 列，instance_config 没有重建冷却/每日计数列。
const oldSchema = `
CREATE TABLE tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	label TEXT NOT NULL,
	token TEXT NOT NULL,
	agent_id INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE instance_cache (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_id INTEGER NOT NULL DEFAULT 0,
	instance_id INTEGER NOT NULL,
	label TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT '',
	region TEXT NOT NULL DEFAULT '',
	type TEXT NOT NULL DEFAULT '',
	image TEXT NOT NULL DEFAULT '',
	ipv4 TEXT NOT NULL DEFAULT '[]',
	ipv6 TEXT NOT NULL DEFAULT '',
	tags TEXT NOT NULL DEFAULT '[]',
	created TEXT NOT NULL DEFAULT '',
	updated TEXT NOT NULL DEFAULT '',
	fetched_at TEXT NOT NULL,
	alive INTEGER NOT NULL DEFAULT 1,
	stale INTEGER NOT NULL DEFAULT 0,
	UNIQUE(token_id, instance_id)
);
CREATE TABLE instance_config (
	cache_id INTEGER PRIMARY KEY,
	has_script INTEGER NOT NULL DEFAULT 0,
	script TEXT NOT NULL DEFAULT '',
	has_password INTEGER NOT NULL DEFAULT 0,
	password TEXT NOT NULL DEFAULT '',
	has_auto_rebuild INTEGER NOT NULL DEFAULT 0,
	user_id INTEGER NOT NULL DEFAULT 0,
	token_id INTEGER NOT NULL DEFAULT 0,
	enabled INTEGER NOT NULL DEFAULT 0,
	port INTEGER NOT NULL DEFAULT 22,
	threshold INTEGER NOT NULL DEFAULT 3,
	interval_sec INTEGER NOT NULL DEFAULT 300,
	fail_count INTEGER NOT NULL DEFAULT 0,
	last_status TEXT NOT NULL DEFAULT '',
	last_detail TEXT NOT NULL DEFAULT '',
	last_check_at TEXT NOT NULL DEFAULT '',
	last_blocked_at TEXT NOT NULL DEFAULT '',
	last_task_id TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE account_config (
	token_id INTEGER PRIMARY KEY,
	user_id INTEGER NOT NULL DEFAULT 0,
	script TEXT NOT NULL DEFAULT '',
	has_script INTEGER NOT NULL DEFAULT 0,
	root_password TEXT NOT NULL DEFAULT '',
	has_password INTEGER NOT NULL DEFAULT 0,
	auto_enabled INTEGER NOT NULL DEFAULT 0,
	auto_port INTEGER NOT NULL DEFAULT 22,
	auto_threshold INTEGER NOT NULL DEFAULT 3,
	auto_interval INTEGER NOT NULL DEFAULT 300,
	updated_at TEXT NOT NULL DEFAULT '',
	has_auto INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
`

// TestOldDBMigration 验证旧库（双机移除/每日上限之前的形状）升级后：
// heal_mode 按旧开关回填、max_rebuild_per_day 默认 3、新列存在、读写正常。
func TestOldDBMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(oldSchema); err != nil {
		t.Fatal(err)
	}
	// 旧库数据：账号已开启自动换 IP（auto_enabled=1）并保存了脚本。
	if _, err := db.Exec(`INSERT INTO tokens (id, user_id, label, token) VALUES(1, 1, 'acc', 'pat')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO instance_cache (token_id, instance_id, fetched_at) VALUES(1, 42, '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO account_config (token_id, user_id, script, has_script, root_password, has_password,
		auto_enabled, auto_port, auto_threshold, auto_interval, has_auto)
		VALUES(1, 1, 'echo hi', 1, '', 0, 1, 22, 3, 300, 1)`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, _, err := Open(path)
	if err != nil {
		t.Fatalf("Open old DB: %v", err)
	}

	// 旧库账号级自愈设置（auto_enabled=1）→ 分发到该 token 的实例（实例级改造迁移）
	cfg, ok := s.SelfHealOf(42)
	if !ok || cfg.Mode != SelfHealRebuild {
		t.Fatalf("heal settings not distributed to instance: %+v ok=%v", cfg, ok)
	}
	if !cfg.Enabled || cfg.Port != 22 || cfg.Threshold != 3 || cfg.IntervalSec != 300 {
		t.Fatalf("old settings lost: %+v", cfg)
	}
	if cfg.MaxRebuildPerDay != 3 {
		t.Fatalf("max_rebuild_per_day = %d, want default 3", cfg.MaxRebuildPerDay)
	}

	// 新列存在：写每日计数/冷却时间应成功，并能在 SelfHeal 视图中读回。
	now := time.Now().UTC()
	if err := s.UpdateAutoRebuildState(42, 0, "rebuilding", "x", now.Format(time.RFC3339),
		"", now.Format(time.RFC3339), 1, now.Format("2006-01-02"), "task-1"); err != nil {
		t.Fatalf("UpdateAutoRebuildState with new cols: %v", err)
	}
	cfg2, _ := s.SelfHealOf(42)
	if cfg2.RebuildsToday != 1 || cfg2.LastActionAt == "" || cfg2.RebuildDay != now.Format("2006-01-02") {
		t.Fatalf("new cols not persisted: %+v", cfg2)
	}

	// 保存带每日上限的配置应成功（实例级写入）。
	if err := s.SetInstanceSelfHeal(42, SelfHeal{
		InstanceID: 42, UserID: 1, TokenID: 1, Mode: SelfHealRebuild, Enabled: true,
		Port: 443, Threshold: 5, IntervalSec: 600, MaxRebuildPerDay: 2,
	}, ""); err != nil {
		t.Fatalf("SetInstanceSelfHeal on old DB: %v", err)
	}
	cfg3, _ := s.SelfHealOf(42)
	if cfg3.MaxRebuildPerDay != 2 || cfg3.Port != 443 {
		t.Fatalf("save lost: %+v", cfg3)
	}
}
