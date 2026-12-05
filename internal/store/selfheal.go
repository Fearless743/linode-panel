package store

import "time"

const (
	SelfHealOff     = "off"
	SelfHealRebuild = "rebuild"
)

type SelfHeal struct {
	TokenID          int                `json:"token_id"`
	UserID           int                `json:"user_id"`
	Mode             string             `json:"mode"`
	Enabled          bool               `json:"enabled"`
	Port             int                `json:"port"`
	Threshold        int                `json:"threshold"`
	IntervalSec      int                `json:"interval_seconds"`
	MaxRebuildPerDay int                `json:"max_rebuild_per_day"`
	Script           string             `json:"script"`
	HasRootPass      bool               `json:"has_root_password"`
	Instances        []SelfHealInstance `json:"instances,omitempty"`
	UpdatedAt        string             `json:"updated_at"`
}

type SelfHealInstance struct {
	CacheID       int    `json:"-"`
	InstanceID    int    `json:"instance_id"`
	FailCount     int    `json:"fail_count"`
	LastStatus    string `json:"last_status"`
	LastDetail    string `json:"last_detail"`
	LastCheckAt   string `json:"last_check_at"`
	LastBlockedAt string `json:"last_blocked_at"`
	LastActionAt  string `json:"last_action_at"`
	RebuildsToday int    `json:"rebuilds_today"`
	RebuildDay    string `json:"rebuild_day"`
	LastTaskID    string `json:"last_task_id"`
}

func normalizeMode(mode string) string {
	if mode == SelfHealRebuild {
		return mode
	}
	return SelfHealOff
}

func (s *Store) SelfHealOf(tokenID int) SelfHeal {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row == nil {
		return SelfHeal{TokenID: tokenID, Mode: SelfHealOff}
	}
	c := SelfHeal{
		TokenID: tokenID, UserID: row.UserID,
		Script: row.Script, HasRootPass: row.HasPassword != 0,
		Mode:    normalizeMode(row.HealMode),
		Enabled: row.AutoEnabled != 0,
		Port:    row.AutoPort, Threshold: row.AutoThreshold,
		IntervalSec: row.AutoInterval, MaxRebuildPerDay: row.MaxRebuildPerDay,
		UpdatedAt: row.UpdatedAt,
	}
	if c.Mode == SelfHealRebuild {
		c.Instances = s.selfHealInstancesLocked(tokenID)
	}
	return c
}

func (s *Store) SelfHeals() []SelfHeal {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []SelfHeal
	for _, row := range s.accountConfig {
		if row.HealMode != SelfHealRebuild {
			continue
		}
		c := SelfHeal{
			TokenID: row.TokenID, UserID: row.UserID,
			Script: row.Script, HasRootPass: row.HasPassword != 0,
			Mode:    SelfHealRebuild,
			Enabled: row.AutoEnabled != 0,
			Port:    row.AutoPort, Threshold: row.AutoThreshold,
			IntervalSec: row.AutoInterval, MaxRebuildPerDay: row.MaxRebuildPerDay,
			UpdatedAt: row.UpdatedAt,
		}
		c.Instances = s.selfHealInstancesLocked(row.TokenID)
		out = append(out, c)
	}
	return out
}

func (s *Store) selfHealInstancesLocked(tokenID int) []SelfHealInstance {
	var out []SelfHealInstance
	for _, r := range s.instanceCache {
		if r.TokenID != tokenID || r.Alive == 0 {
			continue
		}
		inst := SelfHealInstance{CacheID: r.CacheID, InstanceID: r.InstanceID}
		if cfg := s.instanceConfig[r.CacheID]; cfg != nil {
			inst.FailCount = cfg.FailCount
			inst.LastStatus = cfg.LastStatus
			inst.LastDetail = cfg.LastDetail
			inst.LastCheckAt = cfg.LastCheckAt
			inst.LastBlockedAt = cfg.LastBlockedAt
			inst.LastActionAt = cfg.LastActionAt
			inst.RebuildsToday = cfg.RebuildsToday
			inst.RebuildDay = cfg.RebuildDay
			inst.LastTaskID = cfg.LastTaskID
		}
		out = append(out, inst)
	}
	return out
}

func (s *Store) SetSelfHeal(c SelfHeal, rootPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAccountRowLocked(c.TokenID, c.UserID); err != nil {
		return err
	}
	row := s.accountConfig[c.TokenID]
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
	row.AutoEnabled = boolToInt(c.Enabled && mode != SelfHealOff)
	row.AutoPort = c.Port
	row.AutoThreshold = c.Threshold
	row.AutoInterval = c.IntervalSec
	row.MaxRebuildPerDay = c.MaxRebuildPerDay
	row.HasAuto = boolToInt(mode == SelfHealRebuild)
	if c.Script != "" {
		row.Script = c.Script
		row.HasScript = 1
	}
	if rootPassword != "" {
		enc, err := s.encryptSecret(rootPassword)
		if err != nil {
			return err
		}
		row.RootPassword = enc
		row.HasPassword = 1
	}
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteSelfHeal(tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row != nil {
		row.HealMode = SelfHealOff
		row.AutoEnabled = 0
		row.HasAuto = 0
		row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_ = s.saveLocked()
	return nil
}
