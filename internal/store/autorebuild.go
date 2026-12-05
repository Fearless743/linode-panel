package store

import "time"

// AutoRebuild 是单实例自动重建配置的内存视图（自愈设置下沉到实例级后，
// 与 SelfHeal 共用 instance_config 行）。
type AutoRebuild struct {
	CacheID       int    `json:"-"`
	InstanceID    int    `json:"instance_id"`
	UserID        int    `json:"user_id"`
	TokenID       int    `json:"token_id"`
	Enabled       bool   `json:"enabled"`
	Port          int    `json:"port"`
	Threshold     int    `json:"threshold"`
	IntervalSec   int    `json:"interval_seconds"`
	FailCount     int    `json:"fail_count"`
	LastStatus    string `json:"last_status"`
	LastDetail    string `json:"last_detail"`
	LastCheckAt   string `json:"last_check_at"`
	LastBlockedAt string `json:"last_blocked_at"`
	LastTaskID    string `json:"last_task_id"`
	UpdatedAt     string `json:"updated_at"`
}

func (s *Store) SetAutoRebuild(a AutoRebuild) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, _, err := s.cacheIDForInstanceLocked(a.InstanceID, true)
	if err != nil {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row == nil {
		row = &InstanceConfigRow{CacheID: cacheID}
		s.instanceConfig[cacheID] = row
	}
	// 找 token
	var tokenID int
	for _, r := range s.instanceCache {
		if r.CacheID == cacheID && r.TokenID != 0 {
			tokenID = r.TokenID
			break
		}
	}
	if tokenID == 0 {
		tokenID = a.TokenID
	}
	if a.Port <= 0 {
		a.Port = 22
	}
	if a.Threshold <= 0 {
		a.Threshold = 3
	}
	if a.IntervalSec <= 0 {
		a.IntervalSec = 300
	}
	row.HealMode = SelfHealRebuild
	row.Enabled = boolToInt(a.Enabled)
	row.Port = a.Port
	row.Threshold = a.Threshold
	row.IntervalSec = a.IntervalSec
	row.UserID = a.UserID
	row.TokenID = tokenID
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) AutoRebuild(instanceID int) (AutoRebuild, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return AutoRebuild{}, false
	}
	var tokenID int
	for _, r := range s.instanceCache {
		if r.CacheID == cacheID && r.TokenID != 0 {
			tokenID = r.TokenID
			break
		}
	}
	var a AutoRebuild
	a.CacheID = cacheID
	a.InstanceID = instanceID
	cfg := s.instanceConfig[cacheID]
	if cfg != nil && cfg.TokenID != 0 {
		tokenID = cfg.TokenID
	}
	if cfg == nil || cfg.HealMode != SelfHealRebuild {
		return AutoRebuild{}, false
	}
	a.UserID = cfg.UserID
	a.TokenID = tokenID
	a.Enabled = cfg.Enabled != 0
	a.Port = cfg.Port
	a.Threshold = cfg.Threshold
	a.IntervalSec = cfg.IntervalSec
	a.FailCount = cfg.FailCount
	a.LastStatus = cfg.LastStatus
	a.LastDetail = cfg.LastDetail
	a.LastCheckAt = cfg.LastCheckAt
	a.LastBlockedAt = cfg.LastBlockedAt
	a.LastTaskID = cfg.LastTaskID
	a.UpdatedAt = cfg.UpdatedAt
	return a, true
}

func (s *Store) AutoRebuilds(tokenID int) []AutoRebuild {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []AutoRebuild
	// 按实例配置遍历（含无缓存行的 anchor），配置的 TokenID 决定归属
	for _, cfg := range s.instanceConfig {
		if cfg.HealMode != SelfHealRebuild || cfg.TokenID != tokenID {
			continue
		}
		// 缺失实例（Alive=0）：不探测、不触发删除路径
		alive := false
		for _, r := range s.instanceCache {
			if r.CacheID == cfg.CacheID {
				if r.Alive != 0 {
					alive = true
				}
				break
			}
		}
		if !alive {
			continue
		}
		var a AutoRebuild
		a.CacheID = cfg.CacheID
		a.UserID = cfg.UserID
		a.TokenID = cfg.TokenID
		a.Enabled = cfg.Enabled != 0
		a.Port = cfg.Port
		a.Threshold = cfg.Threshold
		a.IntervalSec = cfg.IntervalSec
		a.FailCount = cfg.FailCount
		a.LastStatus = cfg.LastStatus
		a.LastDetail = cfg.LastDetail
		a.LastCheckAt = cfg.LastCheckAt
		a.LastBlockedAt = cfg.LastBlockedAt
		a.LastTaskID = cfg.LastTaskID
		a.UpdatedAt = cfg.UpdatedAt
		for _, r := range s.instanceCache {
			if r.CacheID == cfg.CacheID {
				a.InstanceID = r.InstanceID
				break
			}
		}
		out = append(out, a)
	}
	return out
}

func (s *Store) UpdateAutoRebuildState(instanceID, failCount int, status, detail, checkAt, blockedAt, lastActionAt string, rebuildsToday int, rebuildDay, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row == nil {
		return nil
	}
	row.FailCount = failCount
	if status != "" {
		row.LastStatus = status
	}
	if detail != "" {
		row.LastDetail = detail
	}
	if checkAt != "" {
		row.LastCheckAt = checkAt
	}
	if blockedAt != "" {
		row.LastBlockedAt = blockedAt
	}
	if lastActionAt != "" {
		row.LastActionAt = lastActionAt
	}
	row.RebuildsToday = rebuildsToday
	if rebuildDay != "" {
		row.RebuildDay = rebuildDay
	}
	if taskID != "" {
		row.LastTaskID = taskID
	}
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteAutoRebuild(instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return err
	}
	if row := s.instanceConfig[cacheID]; row != nil {
		row.HealMode = SelfHealOff
		row.Enabled = 0
		row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
		_ = s.saveLocked()
	}
	return nil
}

// UpdateAutoRebuildStateByCache 按 cache_id 更新运行时状态（重建等待轮询用）。
func (s *Store) UpdateAutoRebuildStateByCache(cacheID, failCount int, status, detail, checkAt, blockedAt, lastActionAt string, rebuildsToday int, rebuildDay, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.instanceConfig[cacheID]
	if row == nil {
		return nil
	}
	row.FailCount = failCount
	if status != "" {
		row.LastStatus = status
	}
	if detail != "" {
		row.LastDetail = detail
	}
	if checkAt != "" {
		row.LastCheckAt = checkAt
	}
	if blockedAt != "" {
		row.LastBlockedAt = blockedAt
	}
	if lastActionAt != "" {
		row.LastActionAt = lastActionAt
	}
	row.RebuildsToday = rebuildsToday
	if rebuildDay != "" {
		row.RebuildDay = rebuildDay
	}
	if taskID != "" {
		row.LastTaskID = taskID
	}
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}
