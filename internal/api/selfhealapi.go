package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"linode-panel/internal/store"
)

// ---------- 实例级「被墙自愈」配置（按 vultr-panel 设计） ----------

type selfHealRequest struct {
	Mode             string `json:"mode"`
	Enabled          bool   `json:"enabled"`
	Port             int    `json:"port"`
	Threshold        int    `json:"threshold"`
	IntervalSec      int    `json:"interval_seconds"`
	RootPassword     string `json:"root_password"`
	MaxRebuildPerDay int    `json:"max_rebuild_per_day"`
}

// handleListSelfHeal 返回当前用户全部实例的自愈配置。
func (s *Server) handleListSelfHeal(w http.ResponseWriter, r *http.Request) {
	user, _ := UserFrom(r.Context())
	all := s.Store.SelfHeals()
	out := make([]store.SelfHeal, 0, len(all))
	for _, c := range all {
		if c.UserID == user.ID {
			out = append(out, c)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"self_heal": out})
}

// handleGetSelfHeal 返回单实例的自愈配置（未配置时 404）。
func (s *Server) handleGetSelfHeal(w http.ResponseWriter, r *http.Request) {
	id, user, ok := selfHealInstance(w, r)
	if !ok {
		return
	}
	if !s.ownsInstance(user, id) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "实例不存在"})
		return
	}
	cfg, found := s.Store.SelfHealOf(id)
	if !found {
		writeJSON(w, http.StatusNotFound, errorResponse{Error: "该实例未配置自愈"})
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handlePutSelfHeal 创建或更新单实例的自愈配置。
func (s *Server) handlePutSelfHeal(w http.ResponseWriter, r *http.Request) {
	id, user, ok := selfHealInstance(w, r)
	if !ok {
		return
	}
	if !s.ownsInstance(user, id) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "实例不存在"})
		return
	}
	var req selfHealRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "请求体无效"})
		return
	}
	mode := normalizeSelfHealMode(req.Mode)
	if mode == store.SelfHealOff {
		req.Enabled = false
	}

	port := req.Port
	if port == 0 {
		port = s.sshPort()
	}
	if port < 1 || port > 65535 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "端口必须在 1-65535 之间"})
		return
	}
	threshold := req.Threshold
	if threshold <= 0 {
		threshold = DefaultSelfHealThreshold
	}
	if threshold < 1 || threshold > 20 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "连续失败次数必须在 1-20 之间"})
		return
	}
	interval := req.IntervalSec
	if interval <= 0 {
		interval = int(DefaultSelfHealInterval / time.Second)
	}
	if interval < 30 || interval > 24*3600 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "检测间隔必须在 30 秒到 24 小时之间"})
		return
	}
	maxDay := req.MaxRebuildPerDay
	if maxDay == 0 {
		maxDay = 3
	}
	if maxDay < 0 || maxDay > 20 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "每日重建上限必须在 0-20 之间"})
		return
	}

	cfg := store.SelfHeal{
		InstanceID: id, UserID: user.ID,
		Mode: mode, Enabled: req.Enabled,
		Port: port, Threshold: threshold, IntervalSec: interval,
		MaxRebuildPerDay: maxDay,
	}
	// token 归属：实例缓存行带 token；实例无缓存行时用用户首个 token
	tokenID := s.instanceTokenID(user, id)
	if tokenID > 0 {
		cfg.TokenID = tokenID
	}
	if err := s.Store.SetInstanceSelfHeal(id, cfg, req.RootPassword); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "保存自愈配置失败"})
		return
	}
	if req.Enabled && s.selfHealMonitor != nil {
		go s.selfHealMonitor.checkNow(context.Background(), cfg)
	}
	writeJSON(w, http.StatusOK, cfg)
}

// handleDeleteSelfHeal 关闭单实例的自愈配置（实例本身保留）。
func (s *Server) handleDeleteSelfHeal(w http.ResponseWriter, r *http.Request) {
	id, user, ok := selfHealInstance(w, r)
	if !ok {
		return
	}
	if !s.ownsInstance(user, id) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "自愈配置不存在"})
		return
	}
	if err := s.Store.DeleteInstanceSelfHeal(id); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "删除自愈配置失败"})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

// handleCheckSelfHeal 立即探测一次并返回最新状态。
func (s *Server) handleCheckSelfHeal(w http.ResponseWriter, r *http.Request) {
	id, user, ok := selfHealInstance(w, r)
	if !ok {
		return
	}
	cfg, found := s.Store.SelfHealOf(id)
	if !found || !cfg.Enabled {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "该实例未开启自愈"})
		return
	}
	if cfg.UserID != user.ID {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "该实例未开启自愈"})
		return
	}
	if s.selfHealMonitor == nil {
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: "自愈监测未启用"})
		return
	}
	s.selfHealMonitor.checkNow(context.Background(), cfg)
	writeJSON(w, http.StatusOK, cfg)
}

// selfHealInstance 解析路径里的实例 ID，并取回当前用户。
func selfHealInstance(w http.ResponseWriter, r *http.Request) (int, store.User, bool) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "实例 ID 无效"})
		return 0, store.User{}, false
	}
	user, _ := UserFrom(r.Context())
	return id, user, true
}

// ownsInstance 判断实例是否属于当前用户的某个 token。
func (s *Server) ownsInstance(user store.User, instanceID int) bool {
	return s.instanceTokenID(user, instanceID) > 0
}

// instanceTokenID 返回实例所属的 token ID（须属于该用户），无则 0。
func (s *Server) instanceTokenID(user store.User, instanceID int) int {
	for _, t := range s.Store.TokensOf(user.ID) {
		if s.Store.InstanceOwnedByToken(instanceID, t.ID) {
			return t.ID
		}
	}
	return 0
}

func normalizeSelfHealMode(mode string) string {
	switch mode {
	case store.SelfHealRebuild:
		return mode
	default:
		return store.SelfHealOff
	}
}

// checkNow 立即探测一次（cfg 为单实例配置）。
func (m *SelfHealMonitor) checkNow(ctx context.Context, cfg store.SelfHeal) {
	m.checkInstance(ctx, cfg)
}

// selfHealToken 解析路径里的账号 ID（/api/account/{tid}/config 用），并取回当前用户。
func selfHealToken(w http.ResponseWriter, r *http.Request) (int, store.User, bool) {
	tid, err := strconv.Atoi(r.PathValue("tid"))
	if err != nil || tid <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "账号 ID 无效"})
		return 0, store.User{}, false
	}
	user, _ := UserFrom(r.Context())
	return tid, user, true
}

// ownsToken 判断 token 是否属于当前用户。
func (s *Server) ownsToken(user store.User, tid int) bool {
	for _, t := range s.Store.TokensOf(user.ID) {
		if t.ID == tid {
			return true
		}
	}
	return false
}
