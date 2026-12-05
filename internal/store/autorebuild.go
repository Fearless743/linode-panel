package store

import "time"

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
	cacheID, ok, err := s.cacheIDForInstanceLocked(a.InstanceID, true)
	if err != nil || !ok {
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
	arow := s.accountConfig[tokenID]
	if arow == nil {
		arow = &AccountConfigRow{TokenID: tokenID, AutoPort: 22, AutoThreshold: 3, AutoInterval: 300, MaxRebuildPerDay: 3}
		s.accountConfig[tokenID] = arow
	}
	row.HasAuto = 1
	row.Enabled = boolToInt(a.Enabled)
	if a.Port > 0 {
		row.Port = a.Port
		arow.AutoPort = a.Port
	}
	if a.Threshold > 0 {
		row.Threshold = a.Threshold
		arow.AutoThreshold = a.Threshold
	}
	if a.IntervalSec > 0 {
		row.IntervalSec = a.IntervalSec
		arow.AutoInterval = a.IntervalSec
	}
	row.UserID = a.UserID
	row.TokenID = tokenID
	arow.UserID = a.UserID
	arow.AutoEnabled = boolToInt(a.Enabled)
	arow.HealMode = SelfHealRebuild
	arow.HasAuto = 1
	arow.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	row.UpdatedAt = arow.UpdatedAt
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
	if cfg != nil {
		a.UpdatedAt = cfg.UpdatedAt
	}
	if cfg != nil && cfg.HasAuto != 0 {
		// 新 schema：设置存在实例级配置里
		a.UserID = cfg.UserID
		a.TokenID = cfg.TokenID
		a.Enabled = cfg.Enabled != 0
		a.Port = cfg.Port
		a.Threshold = cfg.Threshold
		a.IntervalSec = cfg.IntervalSec
	} else if arow := s.accountConfig[tokenID]; arow != nil {
		// 旧 schema：设置在账号级配置里
		a.UserID = arow.UserID
		a.TokenID = tokenID
		a.Enabled = arow.AutoEnabled != 0
		a.Port = arow.AutoPort
		a.Threshold = arow.AutoThreshold
		a.IntervalSec = arow.AutoInterval
	}
	if cfg != nil {
		a.FailCount = cfg.FailCount
		a.LastStatus = cfg.LastStatus
		a.LastDetail = cfg.LastDetail
		a.LastCheckAt = cfg.LastCheckAt
		a.LastBlockedAt = cfg.LastBlockedAt
		a.LastTaskID = cfg.LastTaskID
		a.UpdatedAt = cfg.UpdatedAt
	}
	return a, true
}

func (s *Store) AutoRebuilds(tokenID int) []AutoRebuild {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []AutoRebuild
	// 按实例配置遍历（含无缓存行的 anchor），配置的 TokenID 决定归属
	for _, cfg := range s.instanceConfig {
		if cfg.HasAuto == 0 || cfg.TokenID != tokenID {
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
	return s.updateStateRowLocked(cacheID, failCount, status, detail, checkAt, blockedAt, lastActionAt, rebuildsToday, rebuildDay, taskID)
}

func (s *Store) UpdateAutoRebuildStateByCache(cacheID, failCount int, status, detail, checkAt, blockedAt, lastActionAt string, rebuildsToday int, rebuildDay, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateStateRowLocked(cacheID, failCount, status, detail, checkAt, blockedAt, lastActionAt, rebuildsToday, rebuildDay, taskID)
}

func (s *Store) updateStateRowLocked(cacheID, failCount int, status, detail, checkAt, blockedAt, lastActionAt string, rebuildsToday int, rebuildDay, taskID string) error {
	row := s.instanceConfig[cacheID]
	if row == nil {
		row = &InstanceConfigRow{CacheID: cacheID}
		s.instanceConfig[cacheID] = row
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
	if rebuildsToday != 0 {
		row.RebuildsToday = rebuildsToday
	}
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

func (s *Store) DeleteAutoRebuildState(instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row != nil {
		row.FailCount = 0
		row.LastStatus = ""
		row.LastDetail = ""
		row.LastCheckAt = ""
		row.LastBlockedAt = ""
		row.LastActionAt = ""
		row.RebuildsToday = 0
		row.RebuildDay = ""
		row.LastTaskID = ""
		row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_ = s.saveLocked()
	return nil
}
