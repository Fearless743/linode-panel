package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"linode-panel/internal/store"
)

// ---------- 账号级「被墙自愈」统一配置 ----------

type selfHealRequest struct {
	Mode         string `json:"mode"`
	Enabled      bool   `json:"enabled"`
	Port         int    `json:"port"`
	Threshold    int    `json:"threshold"`
	IntervalSec  int    `json:"interval_seconds"`
	Script       string `json:"script"`
	RootPassword string `json:"root_password"`
	MaxRebuildPerDay int `json:"max_rebuild_per_day"`
}

// handleListSelfHeal 返回当前用户全部账号的自愈配置。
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

// handleGetSelfHeal 返回某账号的自愈配置（从未配置过时 mode=off）。
func (s *Server) handleGetSelfHeal(w http.ResponseWriter, r *http.Request) {
	tid, user, ok := selfHealToken(w, r)
	if !ok {
		return
	}
	if !s.ownsToken(user, tid) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "账号不存在"})
		return
	}
	writeJSON(w, http.StatusOK, s.Store.SelfHealOf(tid))
}

// handlePutSelfHeal 创建或更新账号的自愈配置。
func (s *Server) handlePutSelfHeal(w http.ResponseWriter, r *http.Request) {
	tid, user, ok := selfHealToken(w, r)
	if !ok {
		return
	}
	var req selfHealRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "请求体无效"})
		return
	}
	if !s.ownsToken(user, tid) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "账号不存在"})
		return
	}
	mode := normalizeSelfHealMode(req.Mode)
	if mode == store.SelfHealOff {
		req.Enabled = false
	}

	existing := s.Store.SelfHealOf(tid)
	port := req.Port
	if port == 0 {
		port = existing.Port
	}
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
		maxDay = existing.MaxRebuildPerDay
	}
	if maxDay == 0 {
		maxDay = 3
	}
	if maxDay < 0 || maxDay > 20 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "每日重建上限必须在 0-20 之间"})
		return
	}

	script := strings.TrimSpace(req.Script)
	if script == "" && strings.TrimSpace(existing.Script) != "" {
		script = existing.Script
	}

	cfg := store.SelfHeal{
		TokenID: tid, UserID: user.ID, Mode: mode, Enabled: req.Enabled,
		Port: port, Threshold: threshold, IntervalSec: interval, Script: script,
		MaxRebuildPerDay: maxDay,
	}
	if err := s.Store.SetSelfHeal(cfg, req.RootPassword); err != nil {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "保存自愈配置失败"})
		return
	}
	if req.Enabled && s.selfHealMonitor != nil {
		go s.selfHealMonitor.checkNow(context.Background(), s.Store.SelfHealOf(tid))
	}
	writeJSON(w, http.StatusOK, s.Store.SelfHealOf(tid))
}

// handleDeleteSelfHeal 关闭账号的自愈配置（实例本身保留）。
func (s *Server) handleDeleteSelfHeal(w http.ResponseWriter, r *http.Request) {
	tid, user, ok := selfHealToken(w, r)
	if !ok {
		return
	}
	if !s.ownsToken(user, tid) {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "自愈配置不存在"})
		return
	}
	if err := s.Store.DeleteSelfHeal(tid); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "删除自愈配置失败"})
		return
	}
	writeJSON(w, http.StatusOK, okResponse{OK: true})
}

// handleCheckSelfHeal 立即探测一次并返回最新状态。
func (s *Server) handleCheckSelfHeal(w http.ResponseWriter, r *http.Request) {
	tid, user, ok := selfHealToken(w, r)
	if !ok {
		return
	}
	cfg := s.Store.SelfHealOf(tid)
	if cfg.TokenID != tid || cfg.UserID != user.ID || !cfg.Enabled {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "该账号未开启自愈"})
		return
	}
	if s.selfHealMonitor == nil {
		writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: "自愈监测未启用"})
		return
	}
	s.selfHealMonitor.checkNow(context.Background(), cfg)
	writeJSON(w, http.StatusOK, s.Store.SelfHealOf(tid))
}

// selfHealToken 解析路径里的账号 ID，并取回当前用户。
func selfHealToken(w http.ResponseWriter, r *http.Request) (int, store.User, bool) {
	tid, err := strconv.Atoi(r.PathValue("tid"))
	if err != nil || tid <= 0 {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "账号 ID 无效"})
		return 0, store.User{}, false
	}
	user, _ := UserFrom(r.Context())
	return tid, user, true
}

func (s *Server) ownsToken(user store.User, tid int) bool {
	for _, t := range s.Store.TokensOf(user.ID) {
		if t.ID == tid {
			return true
		}
	}
	return false
}

func normalizeSelfHealMode(mode string) string {
	switch mode {
	case store.SelfHealRebuild:
		return mode
	default:
		return store.SelfHealOff
	}
}

// checkNow 立即探测一次。
func (m *SelfHealMonitor) checkNow(ctx context.Context, cfg store.SelfHeal) {
	for _, inst := range cfg.Instances {
		m.checkInstance(ctx, cfg, inst)
	}
}
