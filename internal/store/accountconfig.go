package store

import (
	"time"
)

// AccountConfig 是账号级配置的内存视图。
type AccountConfig struct {
	TokenID          int    `json:"token_id"`
	UserID           int    `json:"user_id"`
	Script           string `json:"script"`
	HasScript        bool   `json:"has_script"`
	RootPassword     string `json:"-"` // 加密存储
	HasRootPassword  bool   `json:"has_root_password"`
	AutoEnabled      bool   `json:"auto_enabled"`
	AutoPort         int    `json:"auto_port"`
	AutoThreshold    int    `json:"auto_threshold"`
	AutoInterval     int    `json:"auto_interval"`
	MaxRebuildPerDay int    `json:"max_rebuild_per_day"`
	HealMode         string `json:"heal_mode"`
	HasAuto          bool   `json:"has_auto"`
	UpdatedAt        string `json:"updated_at"`
}

func (s *Store) AccountConfig(tokenID int) (AccountConfig, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row == nil {
		return AccountConfig{}, false
	}
	cfg := AccountConfig{
		TokenID: tokenID, UserID: row.UserID,
		Script: row.Script, HasScript: row.HasScript != 0,
		HasRootPassword: row.HasPassword != 0,
		AutoEnabled:     row.AutoEnabled != 0,
		AutoPort:        row.AutoPort, AutoThreshold: row.AutoThreshold,
		AutoInterval: row.AutoInterval, MaxRebuildPerDay: row.MaxRebuildPerDay,
		HealMode:  normalizeMode(row.HealMode),
		HasAuto:   row.HasAuto != 0,
		UpdatedAt: row.UpdatedAt,
	}
	return cfg, true
}

func (s *Store) AccountScript(tokenID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row == nil || row.HasScript == 0 {
		return "", false
	}
	return row.Script, true
}

func (s *Store) AccountRootPassword(tokenID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row == nil || row.HasPassword == 0 {
		return "", false
	}
	plain, err := s.decryptSecret(row.RootPassword)
	if err != nil {
		return "", false
	}
	return plain, true
}

func (s *Store) AccountRootPasswordConfigured(tokenID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	return row != nil && row.HasPassword != 0
}

func (s *Store) ensureAccountRowLocked(tokenID, userID int) error {
	if s.accountConfig[tokenID] != nil {
		if userID > 0 {
			s.accountConfig[tokenID].UserID = userID
		}
		return nil
	}
	s.accountConfig[tokenID] = &AccountConfigRow{
		TokenID: tokenID, UserID: userID, AutoPort: 22,
		AutoThreshold: 3, AutoInterval: 300, MaxRebuildPerDay: 3,
	}
	return nil
}

func (s *Store) SetAccountScript(tokenID, userID int, script string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAccountRowLocked(tokenID, userID); err != nil {
		return err
	}
	s.accountConfig[tokenID].Script = script
	s.accountConfig[tokenID].HasScript = 1
	s.accountConfig[tokenID].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteAccountScript(tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row != nil {
		row.HasScript = 0
		row.Script = ""
		_ = s.saveLocked()
	}
	return nil
}

func (s *Store) SetAccountRootPassword(tokenID, userID int, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAccountRowLocked(tokenID, userID); err != nil {
		return err
	}
	enc, err := s.encryptSecret(password)
	if err != nil {
		return err
	}
	s.accountConfig[tokenID].RootPassword = enc
	s.accountConfig[tokenID].HasPassword = 1
	s.accountConfig[tokenID].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteAccountRootPassword(tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row != nil {
		row.HasPassword = 0
		row.RootPassword = ""
		_ = s.saveLocked()
	}
	return nil
}

func (s *Store) SetAccountAutoRebuild(tokenID, userID int, enabled bool, port, threshold, interval int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAccountRowLocked(tokenID, userID); err != nil {
		return err
	}
	row := s.accountConfig[tokenID]
	row.AutoEnabled = boolToInt(enabled)
	if port > 0 {
		row.AutoPort = port
	}
	if threshold > 0 {
		row.AutoThreshold = threshold
	}
	if interval > 0 {
		row.AutoInterval = interval
	}
	row.HasAuto = 1
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if enabled {
		row.HealMode = SelfHealRebuild
	}
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteAccountAutoRebuild(tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.accountConfig[tokenID]
	if row != nil {
		row.AutoEnabled = 0
		row.HasAuto = 0
		row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_ = s.saveLocked()
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
