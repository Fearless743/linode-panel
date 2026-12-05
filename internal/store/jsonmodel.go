package store

import (
	"strings"
	"database/sql"
	"encoding/json"
	"os"
)

// tableColumns returns the column set of a SQLite table.
func tableColumns(db *sql.DB, table string) map[string]bool {
	out := map[string]bool{}
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		// PRAGMA table_info 返回 6 列：cid, name, type, notnull, dflt_value, pk
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk) == nil && name != "" {
			out[name] = true
		}
	}
	return out
}

func containsCol(cols map[string]bool, col string) bool { return cols[col] }

// tableHasColumn reports whether a SQLite table has a column.
func tableHasColumn(db *sql.DB, table, col string) bool {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		_ = rows.Scan(&name)
		if name == col {
			return true
		}
	}
	return false
}

// jsonData 是 JSON 文件存储的全部数据。Store 在内存中维护这些结构，
// 每次变更后调用 Save() 序列化到磁盘。
type jsonData struct {
	Users          []User                          `json:"users"`
	Tokens         []Token                         `json:"tokens"`
	Groups         []Group                         `json:"groups"`
	GroupPerms     map[int][]string                `json:"group_perms"`
	InstanceConfig map[int]*InstanceConfigRow      `json:"instance_config"`
	InstanceCache  []InstanceCacheRow              `json:"instance_cache"`
	AccountConfig  map[int]*AccountConfigRow       `json:"account_config"`
	DDNS           map[int]*DDNSRow                `json:"ddns"`
	CFConfig       *CFRow                          `json:"cf_config"`
	Meta           map[string]string               `json:"meta"`
	AccountOptions map[int]*AccountOptionsSnapshot `json:"account_options"`
	NextUserID     int                             `json:"next_user_id"`
	NextTokenID    int                             `json:"next_token_id"`
	NextGroupID    int                             `json:"next_group_id"`
	NextCacheID    int                             `json:"next_cache_id"`
}

// InstanceConfigRow 是 instance_config 表的内存表示。
type InstanceConfigRow struct {
	CacheID       int    `json:"cache_id"`
	HasScript     int    `json:"has_script"`
	Script        string `json:"script"`
	HasPassword   int    `json:"has_password"`
	Password      string `json:"password"`
	HasAuto       int    `json:"has_auto"`
	UserID        int    `json:"user_id"`
	TokenID       int    `json:"token_id"`
	Enabled       int    `json:"enabled"`
	Port          int    `json:"port"`
	Threshold     int    `json:"threshold"`
	IntervalSec   int    `json:"interval_sec"`
	FailCount     int    `json:"fail_count"`
	LastStatus    string `json:"last_status"`
	LastDetail    string `json:"last_detail"`
	LastCheckAt   string `json:"last_check_at"`
	LastBlockedAt string `json:"last_blocked_at"`
	LastActionAt  string `json:"last_action_at"`
	RebuildsToday int    `json:"rebuilds_today"`
	RebuildDay    string `json:"rebuild_day"`
	LastTaskID    string `json:"last_task_id"`
	HealMode      string `json:"heal_mode"`
	MaxRebuildPerDay int `json:"max_rebuild_per_day"`
	UpdatedAt     string `json:"updated_at"`
}

// AccountConfigRow 是 account_config 表的内存表示。
type AccountConfigRow struct {
	TokenID          int    `json:"token_id"`
	UserID           int    `json:"user_id"`
	Script           string `json:"script"`
	HasScript        int    `json:"has_script"`
	RootPassword     string `json:"root_password"`
	HasPassword      int    `json:"has_password"`
	UpdatedAt        string `json:"updated_at"`
}

// DDNSRow 是 instance_ddns 表的内存表示。
type DDNSRow struct {
	CacheID    int    `json:"cache_id"`
	HasZone    int    `json:"has_zone"`
	ZoneID     string `json:"zone_id"`
	ZoneName   string `json:"zone_name"`
	Hostname   string `json:"hostname"`
	Enabled    *bool  `json:"enabled"`
	TTL        int    `json:"ttl"`
	Proxied    *bool  `json:"proxied"`
	LastStatus string `json:"last_status"`
	LastErr    string `json:"last_err"`
	LastSyncAt string `json:"last_sync_at"`
}

// CFRow 是 cf_config 表的内存表示。
type CFRow struct {
	Email string `json:"email"`
	CFKey string `json:"cf_key"`
}

// Save 将内存数据序列化到 JSON 文件（外部入口，会加锁）。
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

// saveLocked 序列化并写入 JSON 文件（调用方必须已持有 s.mu）。
func (s *Store) saveLocked() error {
	data := s.buildJSON()
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	return nil
}

func (s *Store) buildJSON() *jsonData {
	d := &jsonData{
		Users:          make([]User, len(s.users)),
		Tokens:         make([]Token, len(s.tokens)),
		Groups:         make([]Group, len(s.groups)),
		GroupPerms:     make(map[int][]string, len(s.groups)),
		InstanceConfig: make(map[int]*InstanceConfigRow, len(s.instanceConfig)),
		InstanceCache:  make([]InstanceCacheRow, len(s.instanceCache)),
		AccountConfig:  make(map[int]*AccountConfigRow, len(s.accountConfig)),
		DDNS:           make(map[int]*DDNSRow, len(s.ddns)),
		CFConfig:       s.cfRow,
		Meta:           make(map[string]string, len(s.meta)),
		AccountOptions: make(map[int]*AccountOptionsSnapshot, len(s.accountOptions)),
	}
	copy(d.Users, s.users)
	copy(d.Tokens, s.tokens)
	copy(d.Groups, s.groups)
	for _, g := range s.groups {
		d.GroupPerms[g.ID] = s.groupPerms[g.ID]
	}
	for k, v := range s.instanceConfig {
		d.InstanceConfig[k] = v
	}
	copy(d.InstanceCache, s.instanceCache)
	for k, v := range s.accountConfig {
		d.AccountConfig[k] = v
	}
	for k, v := range s.ddns {
		d.DDNS[k] = v
	}
	for k, v := range s.meta {
		d.Meta[k] = v
	}
	for k, v := range s.accountOptions {
		d.AccountOptions[k] = v
	}
	d.NextUserID = s.nextUserID
	d.NextTokenID = s.nextTokenID
	d.NextGroupID = s.nextGroupID
	d.NextCacheID = s.nextCacheID
	return d
}

// loadJSON 从 JSON 文件加载数据。
func (s *Store) loadJSON(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // 新库，稍后 seed
		}
		return err
	}
	var d jsonData
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	s.users = d.Users
	s.tokens = d.Tokens
	s.groups = d.Groups
	s.groupPerms = d.GroupPerms
	s.instanceConfig = d.InstanceConfig
	s.instanceCache = d.InstanceCache
	s.accountConfig = d.AccountConfig
	s.ddns = d.DDNS
	s.cfRow = d.CFConfig
	s.meta = d.Meta
	s.accountOptions = d.AccountOptions
	s.nextUserID = d.NextUserID
	s.nextTokenID = d.NextTokenID
	s.nextGroupID = d.NextGroupID
	s.nextCacheID = d.NextCacheID
	// 计算 next id（手工/旧文件可能缺失）
	for _, u := range s.users {
		if u.ID >= s.nextUserID {
			s.nextUserID = u.ID + 1
		}
	}
	for _, t := range s.tokens {
		if t.ID >= s.nextTokenID {
			s.nextTokenID = t.ID + 1
		}
	}
	for _, g := range s.groups {
		if g.ID >= s.nextGroupID {
			s.nextGroupID = g.ID + 1
		}
	}
	for _, r := range s.instanceCache {
		if r.CacheID >= s.nextCacheID {
			s.nextCacheID = r.CacheID + 1
		}
	}
	// 敏感字段明文（旧文件/手工写入）→ 加载时加密
	s.encryptLoadedSecrets()
	return nil
}

// encryptLoadedSecrets 把加载进来的明文敏感字段加密（幂等）。
// loadJSON 在未持锁时调用，可以直接用 encryptSecret。
func (s *Store) encryptLoadedSecrets() {
	for i, t := range s.tokens {
		if t.Token != "" && !isEncryptedSecret(t.Token) {
			if enc, err := s.encryptSecret(t.Token); err == nil {
				s.tokens[i].Token = enc
			}
		}
	}
	for _, row := range s.instanceConfig {
		if row.HasPassword != 0 && row.Password != "" && !isEncryptedSecret(row.Password) {
			if enc, err := s.encryptSecret(row.Password); err == nil {
				row.Password = enc
			}
		}
	}
	for _, row := range s.accountConfig {
		if row.HasPassword != 0 && row.RootPassword != "" && !isEncryptedSecret(row.RootPassword) {
			if enc, err := s.encryptSecret(row.RootPassword); err == nil {
				row.RootPassword = enc
			}
		}
	}
	if enc := s.meta["reg_code"]; enc != "" && !isEncryptedSecret(enc) {
		if v, err := s.encryptSecret(enc); err == nil {
			s.meta["reg_code"] = v
		}
	}
	if enc := s.meta["tg_bot_token"]; enc != "" && !isEncryptedSecret(enc) {
		if v, err := s.encryptSecret(enc); err == nil {
			s.meta["tg_bot_token"] = v
		}
	}
	if s.cfRow != nil && s.cfRow.CFKey != "" && !isEncryptedSecret(s.cfRow.CFKey) {
		if enc, err := s.encryptSecret(s.cfRow.CFKey); err == nil {
			s.cfRow.CFKey = enc
		}
	}
}

// migrateFromSQLite 把旧 SQLite .db 文件迁移成 JSON。
// 如果 JSON 已存在则跳过；如果只有 .db 则读取所有表并转换。
func (s *Store) migrateFromSQLite(dbPath, jsonPath string) error {
	if _, err := os.Stat(jsonPath); err == nil {
		return nil // JSON 已存在，不需要迁移
	}
	if _, err := os.Stat(dbPath); err != nil {
		return nil // 两个都不存在，新库
	}
	// 打开旧 SQLite DB
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	d := &jsonData{
		InstanceConfig: make(map[int]*InstanceConfigRow),
		AccountConfig:  make(map[int]*AccountConfigRow),
		DDNS:           make(map[int]*DDNSRow),
		Meta:           make(map[string]string),
	}
	// 读 meta（敏感值加密：reg_code / tg_bot_token）
	rows, err := db.Query("SELECT key, value FROM meta")
	if err == nil {
		for rows.Next() {
			var k, v string
			_ = rows.Scan(&k, &v)
			if (k == "reg_code" || k == "tg_bot_token") && v != "" && !isEncryptedSecret(v) {
				if enc, err := s.encryptSecret(v); err == nil {
					v = enc
				}
			}
			d.Meta[k] = v
		}
		rows.Close()
	}
	// 读 groups + group_perms
	rows, err = db.Query("SELECT id, name FROM groups ORDER BY id")
	if err == nil {
		for rows.Next() {
			var g Group
			_ = rows.Scan(&g.ID, &g.Name)
			d.Groups = append(d.Groups, g)
		}
		rows.Close()
	}
	rows, err = db.Query("SELECT group_id, perm FROM group_perms")
	if err == nil {
		d.GroupPerms = make(map[int][]string)
		for rows.Next() {
			var gid int
			var p string
			_ = rows.Scan(&gid, &p)
			d.GroupPerms[gid] = append(d.GroupPerms[gid], p)
		}
		rows.Close()
	}
	// 读 users
	rows, err = db.Query("SELECT id, username, pwd_hash, group_id FROM users ORDER BY id")
	if err == nil {
		for rows.Next() {
			var u User
			_ = rows.Scan(&u.ID, &u.Username, &u.PwdHash, &u.GroupID)
			d.Users = append(d.Users, u)
		}
		rows.Close()
	}
	// 读 tokens（旧库明文 → 加密）
	rows, err = db.Query("SELECT id, user_id, label, token, agent_id FROM tokens ORDER BY id")
	if err == nil {
		for rows.Next() {
			var t Token
			_ = rows.Scan(&t.ID, &t.UserID, &t.Label, &t.Token, &t.AgentID)
			if t.Token != "" && !isEncryptedSecret(t.Token) {
				enc, err := s.encryptSecret(t.Token)
				if err == nil {
					t.Token = enc
				}
			}
			d.Tokens = append(d.Tokens, t)
		}
		rows.Close()
	}
	// 读 instance_cache（动态探测列，兼容无 id / 无 alive 的旧表）
	cacheCols := tableColumns(db, "instance_cache")
	cacheQuery := "SELECT token_id, instance_id, label, status, region, type, image, ipv4, ipv6, tags, created, updated, fetched_at"
	if cacheCols["alive"] {
		cacheQuery += ", alive"
	}
	if cacheCols["stale"] {
		cacheQuery += ", stale"
	}
	rows, err = db.Query(cacheQuery + " FROM instance_cache")
	if err == nil {
		for rows.Next() {
			var r InstanceCacheRow
			var ipv4, ipv6, tags string
			args := []any{&r.TokenID, &r.InstanceID, &r.Label, &r.Status,
				&r.Region, &r.Type, &r.Image, &ipv4, &ipv6, &tags, &r.Created, &r.Updated, &r.FetchedAt}
			if cacheCols["alive"] {
				args = append(args, &r.Alive)
			}
			if cacheCols["stale"] {
				args = append(args, &r.Stale)
			}
			_ = rows.Scan(args...)
			r.IPV4 = ipv4
			r.IPV6 = ipv6
			r.Tags = tags
			if !cacheCols["alive"] {
				r.Alive = 1 // 旧表无 alive 列：默认存活
			}
			r.CacheID = d.NextCacheID
		d.NextCacheID++
		d.InstanceCache = append(d.InstanceCache, r)
		}
		rows.Close()
	}
	// instance_id → cache_id 映射（旧配置表按 instance_id 关联）
	cacheIDByInstance := make(map[int]int, len(d.InstanceCache))
	for _, r := range d.InstanceCache {
		cacheIDByInstance[r.InstanceID] = r.CacheID
	}
	// 确保每个有配置的实例都有缓存行（anchor）
	ensureAnchor := func(instanceID int) int {
		if id, ok := cacheIDByInstance[instanceID]; ok {
			return id
		}
		r := InstanceCacheRow{CacheID: d.NextCacheID, TokenID: 0, InstanceID: instanceID, Alive: 1}
		d.InstanceCache = append(d.InstanceCache, r)
		d.NextCacheID++
		cacheIDByInstance[instanceID] = r.CacheID
		return r.CacheID
	}
	// 读 instance_config（动态列，兼容 has_auto_rebuild / 缺新列）
	icCols := tableColumns(db, "instance_config")
	icColsList := []string{"cache_id", "has_script", "script", "has_password", "password",
		"user_id", "token_id", "enabled", "port", "threshold", "interval_sec",
		"fail_count", "last_status", "last_detail", "last_check_at", "last_blocked_at",
		"last_task_id", "updated_at"}
	if icCols["has_auto"] {
		icColsList = append(icColsList, "has_auto")
	} else if icCols["has_auto_rebuild"] {
		icColsList = append(icColsList, "has_auto_rebuild")
	}
	if icCols["last_action_at"] {
		icColsList = append(icColsList, "last_action_at")
	}
	if icCols["rebuilds_today"] {
		icColsList = append(icColsList, "rebuilds_today")
	}
	if icCols["rebuild_day"] {
		icColsList = append(icColsList, "rebuild_day")
	}
	if icCols["heal_mode"] {
		icColsList = append(icColsList, "heal_mode")
	}
	if icCols["max_rebuild_per_day"] {
		icColsList = append(icColsList, "max_rebuild_per_day")
	}
	rows, err = db.Query("SELECT " + strings.Join(icColsList, ", ") + " FROM instance_config")
	if err == nil {
		for rows.Next() {
			var r InstanceConfigRow
			args := []any{&r.CacheID, &r.HasScript, &r.Script, &r.HasPassword, &r.Password}
			if icCols["has_auto"] {
				args = append(args, &r.HasAuto)
			} else if icCols["has_auto_rebuild"] {
				var hasAutoRebuild int
				args = append(args, &hasAutoRebuild)
				r.HasAuto = hasAutoRebuild
			}
			args = append(args, &r.UserID, &r.TokenID, &r.Enabled, &r.Port, &r.Threshold,
				&r.IntervalSec, &r.FailCount, &r.LastStatus, &r.LastDetail, &r.LastCheckAt,
				&r.LastBlockedAt)
			if icCols["last_action_at"] {
				args = append(args, &r.LastActionAt)
			}
			if icCols["rebuilds_today"] {
				args = append(args, &r.RebuildsToday)
			}
			if icCols["rebuild_day"] {
				args = append(args, &r.RebuildDay)
			}
			if icCols["heal_mode"] {
				args = append(args, &r.HealMode)
			}
			if icCols["max_rebuild_per_day"] {
				args = append(args, &r.MaxRebuildPerDay)
			}
			args = append(args, &r.LastTaskID, &r.UpdatedAt)
			_ = rows.Scan(args...)
			if r.HasPassword != 0 && r.Password != "" && !isEncryptedSecret(r.Password) {
				if enc, err := s.encryptSecret(r.Password); err == nil {
					r.Password = enc
				}
			}
			d.InstanceConfig[r.CacheID] = &r
		}
		rows.Close()
	} else {
		// 旧形状：instance_scripts / instance_passwords / instance_auto_rebuild
		// 按 instance_id 关联 —— 先收集再合并成配置行（避免互相覆盖）。
		legacyScripts := map[int]string{}
		rows, err = db.Query("SELECT instance_id, script FROM instance_scripts")
		if err == nil {
			for rows.Next() {
				var instanceID int
				var script string
				_ = rows.Scan(&instanceID, &script)
				legacyScripts[instanceID] = script
			}
			rows.Close()
		}
		legacyPasswords := map[int]string{}
		rows, err = db.Query("SELECT instance_id, password FROM instance_passwords")
		if err == nil {
			for rows.Next() {
				var instanceID int
				var pwd string
				_ = rows.Scan(&instanceID, &pwd)
				legacyPasswords[instanceID] = pwd
			}
			rows.Close()
		}
		type legacyRebuild struct {
			Auto   bool
			Row    InstanceConfigRow
		}
		legacyRebuilds := map[int]legacyRebuild{}
		rows, err = db.Query("SELECT instance_id, user_id, token_id, enabled, port, threshold, interval_sec, fail_count, last_status, last_detail, last_check_at, last_blocked_at, last_task_id, updated_at FROM instance_auto_rebuild")
		if err == nil {
			for rows.Next() {
				var r InstanceConfigRow
				var instanceID int
				_ = rows.Scan(&instanceID, &r.UserID, &r.TokenID, &r.Enabled, &r.Port,
					&r.Threshold, &r.IntervalSec, &r.FailCount, &r.LastStatus, &r.LastDetail,
					&r.LastCheckAt, &r.LastBlockedAt, &r.LastTaskID, &r.UpdatedAt)
				legacyRebuilds[instanceID] = legacyRebuild{Auto: true, Row: r}
			}
			rows.Close()
		}
		// 合并：为每个有旧配置的实例建一行
		for instanceID := range legacyScripts {
			ensureAnchor(instanceID)
		}
		for instanceID := range legacyPasswords {
			ensureAnchor(instanceID)
		}
		for instanceID := range legacyRebuilds {
			ensureAnchor(instanceID)
		}
		for instanceID, script := range legacyScripts {
			cfg := d.InstanceConfig[cacheIDByInstance[instanceID]]
			if cfg == nil {
				cfg = &InstanceConfigRow{CacheID: cacheIDByInstance[instanceID]}
				d.InstanceConfig[cfg.CacheID] = cfg
			}
			cfg.HasScript = 1
			cfg.Script = script
		}
		for instanceID, pwd := range legacyPasswords {
			cfg := d.InstanceConfig[cacheIDByInstance[instanceID]]
			if cfg == nil {
				cfg = &InstanceConfigRow{CacheID: cacheIDByInstance[instanceID]}
				d.InstanceConfig[cfg.CacheID] = cfg
			}
			if pwd != "" && !isEncryptedSecret(pwd) {
				if enc, err := s.encryptSecret(pwd); err == nil {
					pwd = enc
				}
			}
			cfg.Password = pwd
			cfg.HasPassword = 1
		}
		for instanceID, lr := range legacyRebuilds {
			cfg := d.InstanceConfig[cacheIDByInstance[instanceID]]
			if cfg == nil {
				cfg = &InstanceConfigRow{CacheID: cacheIDByInstance[instanceID]}
				d.InstanceConfig[cfg.CacheID] = cfg
			}
			r := lr.Row
			r.CacheID = cfg.CacheID
			r.HasAuto = 1
			if r.HealMode == "" {
				r.HealMode = SelfHealRebuild // 旧表只有 has_auto_rebuild：视为重建模式
			}
			// 保留已合并的 script / password
			r.HasScript = cfg.HasScript
			r.Script = cfg.Script
			r.HasPassword = cfg.HasPassword
			r.Password = cfg.Password
			d.InstanceConfig[cfg.CacheID] = &r
		}
	}
	// 读 account_config（脚本/根密码为账号级默认；自愈设置在迁移时分发到实例级）
	acCols := tableColumns(db, "account_config")
	wantCols := []string{"token_id", "user_id", "script", "has_script", "root_password",
		"has_password", "updated_at"}
	for col := range acCols {
		if col == "token_id" || col == "user_id" || col == "script" || col == "has_script" ||
			col == "root_password" || col == "has_password" || col == "updated_at" {
			continue
		}
		wantCols = append(wantCols, col) // 旧表的自愈列：仅用于迁移分发
	}
	acQuery := "SELECT " + strings.Join(wantCols, ", ") + " FROM account_config"
	rows, err = db.Query(acQuery)
	if err == nil {
		for rows.Next() {
			var r AccountConfigRow
			args := []any{&r.TokenID, &r.UserID, &r.Script, &r.HasScript, &r.RootPassword,
				&r.HasPassword, &r.UpdatedAt}
			// 旧表自愈列（heal_mode/auto_* 等）：读入临时变量用于分发
			var healMode string
			var autoEnabled, autoPort, autoThreshold, autoInterval, maxPerDay int
			rest := wantCols[7:]
			for _, col := range rest {
				switch col {
				case "heal_mode":
					args = append(args, &healMode)
				case "auto_enabled":
					args = append(args, &autoEnabled)
				case "auto_port":
					args = append(args, &autoPort)
				case "auto_threshold":
					args = append(args, &autoThreshold)
				case "auto_interval":
					args = append(args, &autoInterval)
				case "max_rebuild_per_day":
					args = append(args, &maxPerDay)
				default:
				var skip string
				args = append(args, &skip)
			}
		}
			_ = rows.Scan(args...)
			if healMode == "" && autoEnabled != 0 {
				healMode = SelfHealRebuild // 旧表无 heal_mode：按 auto_enabled 回填
			}
			if maxPerDay == 0 {
				maxPerDay = 3
			}
			if r.HasPassword != 0 && r.RootPassword != "" && !isEncryptedSecret(r.RootPassword) {
				if enc, err := s.encryptSecret(r.RootPassword); err == nil {
					r.RootPassword = enc
				}
			}
			d.AccountConfig[r.TokenID] = &r
			// 旧库账号级自愈设置 → 分发到该 token 的每个实例（实例级改造迁移）
			if healMode == SelfHealRebuild {
				for _, cr := range d.InstanceCache {
					if cr.TokenID != r.TokenID {
						continue
					}
					cfg := d.InstanceConfig[cr.CacheID]
					if cfg == nil {
						cfg = &InstanceConfigRow{CacheID: cr.CacheID, TokenID: r.TokenID}
						d.InstanceConfig[cr.CacheID] = cfg
					}
					if cfg.HealMode == "" {
						cfg.HealMode = SelfHealRebuild
						cfg.Enabled = autoEnabled
						cfg.Port = autoPort
						cfg.Threshold = autoThreshold
						cfg.IntervalSec = autoInterval
						cfg.MaxRebuildPerDay = maxPerDay
					}
				}
			}
		}
		rows.Close()
	}
	// 读 instance_ddns
	rows, err = db.Query("SELECT cache_id, has_zone, zone_id, zone_name, hostname, enabled, ttl, proxied, last_status, last_err, last_sync_at FROM instance_ddns")
	if err == nil {
		for rows.Next() {
			var r DDNSRow
			var enabled, proxied sql.NullBool
			_ = rows.Scan(&r.CacheID, &r.HasZone, &r.ZoneID, &r.ZoneName, &r.Hostname,
				&enabled, &r.TTL, &proxied, &r.LastStatus, &r.LastErr, &r.LastSyncAt)
			if enabled.Valid {
				b := enabled.Bool
				r.Enabled = &b
			}
			if proxied.Valid {
				b := proxied.Bool
				r.Proxied = &b
			}
			d.DDNS[r.CacheID] = &r
		}
		rows.Close()
	}
	// 读 cf_config（旧库明文 → 加密）
	var cf CFRow
	if err := db.QueryRow("SELECT email, cf_key_enc FROM cf_config WHERE id=1").Scan(&cf.Email, &cf.CFKey); err == nil {
		if cf.CFKey != "" && !isEncryptedSecret(cf.CFKey) {
			if enc, err := s.encryptSecret(cf.CFKey); err == nil {
				cf.CFKey = enc
			}
		}
		d.CFConfig = &cf
	}
	// 计算 next id
	for _, u := range d.Users {
		if u.ID >= d.NextUserID {
			d.NextUserID = u.ID + 1
		}
	}
	for _, t := range d.Tokens {
		if t.ID >= d.NextTokenID {
			d.NextTokenID = t.ID + 1
		}
	}
	for _, g := range d.Groups {
		if g.ID >= d.NextGroupID {
			d.NextGroupID = g.ID + 1
		}
	}
	for _, r := range d.InstanceCache {
		if r.CacheID >= d.NextCacheID {
			d.NextCacheID = r.CacheID + 1
		}
	}
	// 序列化到 JSON
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(jsonPath, b, 0600); err != nil {
		return err
	}
	// 删除旧 DB（可选：保留 .db.bak 备份）
	bakPath := dbPath + ".bak"
	_ = os.Rename(dbPath, bakPath)
	return nil
}
