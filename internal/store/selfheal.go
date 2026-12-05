package store

import "time"

const (
	SelfHealOff     = "off"
	SelfHealRebuild = "rebuild"
)

// SelfHeal 是单实例的被墙自愈配置 + 运行时状态（实例级，按 vultr-panel 设计）。
type SelfHeal struct {
	CacheID       int    `json:"-"`
	InstanceID       int    `json:"instance_id"`
	UserID           int    `json:"user_id"`
	TokenID          int    `json:"token_id"`
	Mode             string `json:"mode"`
	Enabled          bool   `json:"enabled"`
	Port             int    `json:"port"`
	Threshold        int    `json:"threshold"`
	IntervalSec      int    `json:"interval_seconds"`
	MaxRebuildPerDay int    `json:"max_rebuild_per_day"`

	FailCount     int    `json:"fail_count"`
	LastStatus    string `json:"last_status"`
	LastDetail    string `json:"last_detail"`
	LastCheckAt   string `json:"last_check_at"`
	LastBlockedAt string `json:"last_blocked_at"`
	LastActionAt  string `json:"last_action_at"`
	RebuildsToday int    `json:"rebuilds_today"`
	RebuildDay    string `json:"rebuild_day"`
	LastTaskID    string `json:"last_task_id"`
	UpdatedAt     string `json:"updated_at"`
}

func normalizeMode(mode string) string {
	if mode == SelfHealRebuild {
		return mode
	}
	return SelfHealOff
}

// SelfHealOf 返回单实例的自愈配置（未配置时 Mode=off）。
func (s *Store) SelfHealOf(instanceID int) (SelfHeal, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return SelfHeal{}, false
	}
	cfg := s.instanceConfig[cacheID]
	if cfg == nil || cfg.HealMode != SelfHealRebuild {
		return SelfHeal{}, false
	}
	return s.selfHealFromConfigLocked(cfg), true
}

// SelfHealsOf 返回某 token 下所有配置了自愈的实例。
func (s *Store) SelfHealsOf(tokenID int) []SelfHeal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SelfHeal
	for _, cfg := range s.instanceConfig {
		if cfg.HealMode != SelfHealRebuild || cfg.TokenID != tokenID {
			continue
		}
		out = append(out, s.selfHealFromConfigLocked(cfg))
	}
	return out
}

// SelfHeals 返回全部自愈配置（供列表页）。
func (s *Store) SelfHeals() []SelfHeal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SelfHeal
	for _, cfg := range s.instanceConfig {
		if cfg.HealMode != SelfHealRebuild {
			continue
		}
		out = append(out, s.selfHealFromConfigLocked(cfg))
	}
	return out
}

func (s *Store) selfHealFromConfigLocked(cfg *InstanceConfigRow) SelfHeal {
	c := SelfHeal{
		CacheID:          cfg.CacheID,
		InstanceID:       0,
		UserID:           cfg.UserID,
		TokenID:          cfg.TokenID,
		Mode:             normalizeMode(cfg.HealMode),
		Enabled:          cfg.Enabled != 0,
		Port:             cfg.Port,
		Threshold:        cfg.Threshold,
		IntervalSec:      cfg.IntervalSec,
		MaxRebuildPerDay: cfg.MaxRebuildPerDay,
		FailCount:        cfg.FailCount,
		LastStatus:       cfg.LastStatus,
		LastDetail:       cfg.LastDetail,
		LastCheckAt:      cfg.LastCheckAt,
		LastBlockedAt:    cfg.LastBlockedAt,
		LastActionAt:     cfg.LastActionAt,
		RebuildsToday:    cfg.RebuildsToday,
		RebuildDay:       cfg.RebuildDay,
		LastTaskID:       cfg.LastTaskID,
		UpdatedAt:        cfg.UpdatedAt,
	}
	for _, r := range s.instanceCache {
		if r.CacheID == cfg.CacheID {
			c.InstanceID = r.InstanceID
			break
		}
	}
	return c
}

// SetInstanceSelfHeal 创建或更新单实例的自愈配置。
func (s *Store) SetInstanceSelfHeal(instanceID int, c SelfHeal, rootPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, _, err := s.cacheIDForInstanceLocked(instanceID, true)
	if err != nil {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row == nil {
		row = &InstanceConfigRow{CacheID: cacheID}
		s.instanceConfig[cacheID] = row
	}
	mode := normalizeMode(c.Mode)
	if c.Port <= 0 {
		c.Port = 22
	}
	if c.Threshold <= 0 {
		c.Threshold = 3
	}
	if c.IntervalSec <= 0 {
		c.IntervalSec = 300
	}
	if c.MaxRebuildPerDay < 0 {
		c.MaxRebuildPerDay = 0
	}
	if c.MaxRebuildPerDay > 20 {
		c.MaxRebuildPerDay = 20
	}
	row.HealMode = mode
	row.Enabled = boolToInt(c.Enabled && mode != SelfHealOff)
	row.Port = c.Port
	row.Threshold = c.Threshold
	row.IntervalSec = c.IntervalSec
	row.MaxRebuildPerDay = c.MaxRebuildPerDay
	// token/user 归属
	for _, r := range s.instanceCache {
		if r.CacheID == cacheID && r.TokenID != 0 {
			row.TokenID = r.TokenID
			break
		}
	}
	if row.TokenID == 0 {
		row.TokenID = c.TokenID
	}
	if row.UserID == 0 {
		row.UserID = c.UserID
	}
	if rootPassword != "" {
		enc, err := s.encryptSecret(rootPassword)
		if err != nil {
			return err
		}
		row.Password = enc
		row.HasPassword = 1
	}
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

// DeleteInstanceSelfHeal 关闭单实例的自愈配置（mode=off）。
func (s *Store) DeleteInstanceSelfHeal(instanceID int) error {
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
