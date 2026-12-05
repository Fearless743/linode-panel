package store

type DDNSConfig struct {
	CacheID    int    `json:"-"`
	InstanceID int    `json:"instance_id"`
	Enabled    bool   `json:"enabled"`
	ZoneID     string `json:"zone_id"`
	ZoneName   string `json:"zone_name"`
	Hostname   string `json:"hostname"`
	TTL        int    `json:"ttl"`
	Proxied    bool   `json:"proxied"`
	LastSyncAt string `json:"last_sync_at"`
	LastStatus string `json:"last_status"`
	LastError  string `json:"last_error"`
}

func fillDDNSDefaults(c *DDNSConfig) {
	if c.TTL == 0 {
		c.TTL = 300
	}
}

func (s *Store) GetDDNS(cacheID int) *DDNSConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getDDNSLocked(cacheID)
}

func (s *Store) getDDNSLocked(cacheID int) *DDNSConfig {
	row := s.ddns[cacheID]
	if row == nil {
		return nil
	}
	c := DDNSConfig{
		CacheID: cacheID, Enabled: row.Enabled != nil && *row.Enabled,
		ZoneID: row.ZoneID, ZoneName: row.ZoneName, Hostname: row.Hostname,
		TTL: row.TTL, Proxied: row.Proxied != nil && *row.Proxied,
		LastSyncAt: row.LastSyncAt, LastStatus: row.LastStatus, LastError: row.LastErr,
	}
	fillDDNSDefaults(&c)
	return &c
}

func (s *Store) ListDDNS() []DDNSConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []DDNSConfig
	for _, row := range s.ddns {
		out = append(out, *s.getDDNSLocked(row.CacheID))
	}
	return out
}

type DDNSRequest struct {
	Enabled  *bool
	ZoneID   *string
	ZoneName *string
	Hostname *string
	TTL      *int
	Proxied  *bool
}

func (s *Store) SetDDNS(cacheID int, req DDNSRequest) (*DDNSConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.ddns[cacheID]
	if row == nil {
		row = &DDNSRow{CacheID: cacheID, TTL: 300}
		s.ddns[cacheID] = row
	}
	if req.Enabled != nil {
		b := *req.Enabled
		row.Enabled = &b
	}
	if req.ZoneID != nil {
		row.ZoneID = *req.ZoneID
	}
	if req.ZoneName != nil {
		row.ZoneName = *req.ZoneName
	}
	if req.Hostname != nil {
		row.Hostname = *req.Hostname
	}
	if req.TTL != nil && *req.TTL > 0 {
		row.TTL = *req.TTL
	}
	if req.Proxied != nil {
		b := *req.Proxied
		row.Proxied = &b
	}
	_ = s.saveLocked()
	return s.getDDNSLocked(cacheID), nil
}

func (s *Store) DeleteDDNS(cacheID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ddns, cacheID)
	_ = s.saveLocked()
	return nil
}

func (s *Store) PatchDDNS(cacheID int, status, errMsg, syncAt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.ddns[cacheID]
	if row != nil {
		row.LastStatus = status
		row.LastErr = errMsg
		row.LastSyncAt = syncAt
	}
	_ = s.saveLocked()
	return nil
}

func (s *Store) MoveDDNS(oldCacheID, newCacheID int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if oldCacheID <= 0 || newCacheID <= 0 || oldCacheID == newCacheID {
		return
	}
	row := s.ddns[oldCacheID]
	if row != nil {
		s.ddns[newCacheID] = row
		delete(s.ddns, oldCacheID)
		_ = s.saveLocked()
	}
}

func (s *Store) InitDDNS() error { return nil }
