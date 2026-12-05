package store

type NotifyConfig struct {
	Enabled  bool   `json:"enabled"`
	ChatID   string `json:"chat_id"`
	HasToken bool   `json:"has_token"`
}

func (s *Store) GetNotifyConfig() NotifyConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return NotifyConfig{
		Enabled:  s.meta["tg_enabled"] == "1",
		ChatID:   s.meta["tg_chat_id"],
		HasToken: s.meta["tg_bot_token"] != "",
	}
}

func (s *Store) SetNotifyConfig(enabled bool, chatID, botToken string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev := "0"
	if enabled {
		ev = "1"
	}
	s.meta["tg_enabled"] = ev
	s.meta["tg_chat_id"] = chatID
	if botToken != "" {
		enc, err := s.encryptSecret(botToken)
		if err != nil {
			return err
		}
		s.meta["tg_bot_token"] = enc
	}
	_ = s.saveLocked()
	return nil
}

func (s *Store) NotifyTarget() (token, chatID string, enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.meta["tg_enabled"] != "1" {
		return "", "", false
	}
	chatID = s.meta["tg_chat_id"]
	enc := s.meta["tg_bot_token"]
	if enc == "" || chatID == "" {
		return "", "", false
	}
	plain, err := s.decryptSecret(enc)
	if err != nil || plain == "" {
		return "", "", false
	}
	return plain, chatID, true
}
