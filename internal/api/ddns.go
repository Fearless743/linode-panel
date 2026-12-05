package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"linode-panel/internal/cf"
	"linode-panel/internal/store"
)

// ---------- DDNS（按实例）----------

type ddnsRequest struct {
	Enabled  *bool   `json:"enabled"`
	ZoneID   *string `json:"zone_id"`
	ZoneName *string `json:"zone_name"`
	Hostname *string `json:"hostname"`
	TTL      *int    `json:"ttl"`
	Proxied  *bool   `json:"proxied"`
}

// handleGetDDNS 返回实例的 DDNS 配置。
func (s *Server) handleGetDDNS(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	cacheID, ok := s.cacheIDForInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "实例不存在"})
		return
	}
	cfg := s.Store.GetDDNS(cacheID)
	if cfg == nil {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false})
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handlePutDDNS 创建或更新实例的 DDNS 配置。
func (s *Server) handlePutDDNS(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	cacheID, ok := s.cacheIDForInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "实例不存在"})
		return
	}
	var req ddnsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "请求体无效"})
		return
	}
	// 校验：启用时 zone/hostname 不能为空
	if req.Enabled != nil && *req.Enabled {
		if (req.ZoneID == nil || *req.ZoneID == "") || (req.Hostname == nil || *req.Hostname == "") {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "启用 DDNS 时必须填写域名区和主机名"})
			return
		}
	}
	cfg, err := s.Store.SetDDNS(cacheID, store.DDNSRequest{
		Enabled:  req.Enabled,
		ZoneID:   req.ZoneID,
		ZoneName: req.ZoneName,
		Hostname: req.Hostname,
		TTL:      req.TTL,
		Proxied:  req.Proxied,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "保存 DDNS 配置失败"})
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handleDeleteDDNS 删除实例的 DDNS 配置。
func (s *Server) handleDeleteDDNS(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	cacheID, ok := s.cacheIDForInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "实例不存在"})
		return
	}
	if err := s.Store.DeleteDDNS(cacheID); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "删除 DDNS 配置失败"})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

// handleSyncDDNS 立即同步一次 DDNS。
func (s *Server) handleSyncDDNS(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	cacheID, ok := s.cacheIDForInstance(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "实例不存在"})
		return
	}
	cfg := s.Store.GetDDNS(cacheID)
	if cfg == nil || !cfg.Enabled {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "该实例未启用 DDNS"})
		return
	}
	if err := s.syncDDNSForInstance(cacheID, cfg); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.Store.GetDDNS(cacheID))
}

// cacheIDForInstance 返回实例对应的 cache_id。
func (s *Server) cacheIDForInstance(instanceID int) (int, bool) {
	for _, row := range s.Store.CachedInstanceRows(0) {
		if row.Instance.ID == instanceID {
			return row.CacheID, true
		}
	}
	// 尝试从缓存查找
	if row, ok := s.Store.InstanceCacheRow(0, instanceID); ok {
		return row.CacheID, true
	}
	return 0, false
}

// syncDDNSForInstance 同步单个实例的 DDNS 记录。
func (s *Server) syncDDNSForInstance(cacheID int, cfg *store.DDNSConfig) error {
	cfCfg := s.Store.GetCFConfig()
	if !cfCfg.HasKey {
		return errDDNSNoCF
	}
	key, err := s.Store.CFKey()
	if err != nil {
		return err
	}
	client := cf.New(cfCfg.Email, key)

	// 获取实例当前 IP
	inst, _ := s.Store.CachedInstance(cfg.InstanceID)
	ip := ""
	if len(inst.IPv4) > 0 {
		ip = inst.IPv4[0]
	}
	if ip == "" {
		_ = s.Store.PatchDDNS(cacheID, "error", "实例没有公网 IPv4，跳过同步", "")
		return errDDNSNoIP
	}

	hostname := cfg.Hostname
	// 自动补全：如果 hostname 不含点，自动追加 zone_name
	if cfg.ZoneName != "" && !containsDot(hostname) {
		hostname = hostname + "." + cfg.ZoneName
	}

	_, err = client.UpsertRecord(cfg.ZoneID, hostname, ip, cfg.TTL, cfg.Proxied)
	if err != nil {
		_ = s.Store.PatchDDNS(cacheID, "error", err.Error(), "")
		return err
	}
	_ = s.Store.PatchDDNS(cacheID, "ok", "", time.Now().UTC().Format(time.RFC3339))
	return nil
}

func containsDot(s string) bool {
	for _, r := range s {
		if r == '.' {
			return true
		}
	}
	return false
}

var (
	errDDNSNoCF = errors.New("尚未配置 Cloudflare 凭证，请先在设置中填写")
	errDDNSNoIP = errors.New("实例没有公网 IPv4，无法同步 DDNS")
)

// ---------- Cloudflare 全局配置 ----------

type cfRequest struct {
	Email  string `json:"email"`
	APIKey string `json:"api_key"`
}

// handleGetCF 返回 Cloudflare 全局配置（不含 Key）。
func (s *Server) handleGetCF(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.GetCFConfig())
}

// handlePutCF 设置 Cloudflare 全局配置。
func (s *Server) handlePutCF(w http.ResponseWriter, r *http.Request) {
	var req cfRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "请求体无效"})
		return
	}
	if req.Email == "" && req.APIKey == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "邮箱与 API Key 至少填一项（Token 模式邮箱可空）"})
		return
	}
	cfg, err := s.Store.SetCFConfig(req.Email, req.APIKey)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "保存 Cloudflare 配置失败"})
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handleCFZones 列出 Cloudflare 账号下的域名区（DDNS 配置下拉用）。
func (s *Server) handleCFZones(w http.ResponseWriter, r *http.Request) {
	cfCfg := s.Store.GetCFConfig()
	if !cfCfg.HasKey {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "尚未配置 Cloudflare 凭证"})
		return
	}
	key, err := s.Store.CFKey()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: err.Error()})
		return
	}
	zones, err := cf.New(cfCfg.Email, key).ListZones()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: err.Error()})
		return
	}
	out := make([]map[string]any, 0, len(zones))
	for _, z := range zones {
		out = append(out, map[string]any{"id": z.ID, "name": z.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"zones": out})
}

// helper: parseID is already defined in rebuild.go but we need strconv
var _ = strconv.Atoi
