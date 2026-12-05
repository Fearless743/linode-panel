package store

import "fmt"

type CFConfig struct {
	Email     string `json:"email"`
	HasKey    bool   `json:"has_key"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

func (s *Store) GetCFConfig() CFConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfRow == nil {
		return CFConfig{}
	}
	return CFConfig{Email: s.cfRow.Email, HasKey: s.cfRow.CFKey != "", UpdatedAt: ""}
}

func (s *Store) SetCFConfig(email, apiKey string) (CFConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfRow == nil {
		s.cfRow = &CFRow{}
	}
	if email != "" {
		s.cfRow.Email = email
	}
	if apiKey != "" {
		enc, err := s.encryptSecret(apiKey)
		if err != nil {
			return CFConfig{}, err
		}
		s.cfRow.CFKey = enc
	}
	_ = s.saveLocked()
	return CFConfig{Email: s.cfRow.Email, HasKey: s.cfRow.CFKey != ""}, nil
}

func (s *Store) CFKey() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfRow == nil || s.cfRow.CFKey == "" {
		return "", fmt.Errorf("未配置 Cloudflare API Key")
	}
	return s.decryptSecret(s.cfRow.CFKey)
}

func (s *Store) ensureCFConfigTable() error { return nil }
