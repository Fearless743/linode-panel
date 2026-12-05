package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"linode-panel/internal/linode"
	"linode-panel/internal/store"
)

// DefaultBlockCheckAPI 是从国内探测 IP 可达性的接口。
const DefaultBlockCheckAPI = "https://api.24kplus.com/ipcheck"

// 自愈监测默认参数。
const (
	DefaultSelfHealPort      = 22
	DefaultSelfHealThreshold = 3
	DefaultSelfHealInterval  = 5 * time.Minute
	// rebuildCooldown 是触发重建后的冷却期：期间不再探测该实例，
	// 防止重建还在进行时下一轮 tick 重复触发。
	rebuildCooldown = 15 * time.Minute
	// selfHealProbeConcurrency 是并行探测的上限：探测接口是第三方 API，
	// 过高会触发限流；8 足够。
	selfHealProbeConcurrency = 8
)

// SelfHealMonitor 是「被墙自愈」后台监测器（rebuild 模式）：
// 探测账号下每台实例，达到阈值且未超每日上限后删机重建换 IP。
type SelfHealMonitor struct {
	srv      *Server
	checkAPI string
	tick     time.Duration
	client   *http.Client
	log      *slog.Logger

	checkFn func(ctx context.Context, ip string, port int) blockCheckResult
	lck     sync.Map
}

func NewSelfHealMonitor(srv *Server, checkAPI string, tick time.Duration, log *slog.Logger, client *http.Client) *SelfHealMonitor {
	m := &SelfHealMonitor{srv: srv, checkAPI: checkAPI, tick: tick, log: log, client: client}
	m.checkFn = m.apiBlockCheck
	return m
}

func (m *SelfHealMonitor) Run(ctx context.Context) {
	ticker := time.NewTicker(m.tick)
	defer ticker.Stop()
	m.tickOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.tickOnce(ctx)
		}
	}
}

func (m *SelfHealMonitor) tickOnce(ctx context.Context) {
	var cfgs []store.SelfHeal
	for _, cfg := range m.srv.Store.SelfHeals() {
		if cfg.Enabled && ctx.Err() == nil {
			cfgs = append(cfgs, cfg)
		}
	}
	if len(cfgs) == 0 {
		return
	}
	// 各实例的探测相互独立（CheckOne 只碰自己的配置），用有界并发并行探测：
	// 串行时一轮 tick = N × (API 调用 + 探测)，实例多时一轮要几十秒。
	sem := make(chan struct{}, selfHealProbeConcurrency)
	var wg sync.WaitGroup
	for _, cfg := range cfgs {
		wg.Add(1)
		go func(cfg store.SelfHeal) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			for _, inst := range cfg.Instances {
				if ctx.Err() != nil {
					return
				}
				m.checkInstance(ctx, cfg, inst)
			}
		}(cfg)
	}
	wg.Wait()
}

func (m *SelfHealMonitor) now() string { return time.Now().UTC().Format(time.RFC3339) }

// dueInstance 判断单个实例是否到了探测时间（间隔 + 重建冷却）。
func (m *SelfHealMonitor) dueInstance(inst store.SelfHealInstance, intervalSec int) bool {
	if inst.LastCheckAt == "" {
		return true
	}
	last, err := time.Parse(time.RFC3339, inst.LastCheckAt)
	if err != nil {
		return true
	}
	gap := time.Duration(intervalSec) * time.Second
	if gap <= 0 {
		gap = DefaultSelfHealInterval
	}
	if time.Since(last) < gap {
		return false
	}
	// 重建冷却期：触发重建后 15 分钟内不再探测。
	if inst.LastActionAt != "" {
		if actionAt, err := time.Parse(time.RFC3339, inst.LastActionAt); err == nil &&
			time.Since(actionAt) < rebuildCooldown {
			return false
		}
	}
	return true
}

// checkInstance 探测一台实例，达到阈值且未超每日上限则触发重建。
func (m *SelfHealMonitor) checkInstance(ctx context.Context, cfg store.SelfHeal, inst store.SelfHealInstance) {
	id := inst.InstanceID
	if !m.dueInstance(inst, cfg.IntervalSec) {
		return
	}
	if m.srv.Tasks != nil && m.srv.Tasks.Busy(id) {
		_ = m.srv.Store.UpdateAutoRebuildState(id, inst.FailCount, "rebuilding",
			"重建任务进行中，跳过检测", m.now(), "", "", 0, "", "")
		return
	}
	pat, err := m.srv.Store.TokenPAT(cfg.UserID, cfg.TokenID)
	if err != nil {
		m.log.Warn("自愈: 取 PAT 失败", "instance_id", id, "error", err)
		return
	}
	cur, err := m.srv.clientFor(pat).GetInstance(ctx, id)
	if err != nil {
		var apiErr *linode.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
			m.log.Info("自愈: 实例不存在，标记缓存失效", "instance_id", id)
			_ = m.srv.Store.MarkInstanceMissing(cfg.TokenID, id)
			return
		}
		m.log.Warn("自愈: 读取实例失败", "instance_id", id, "error", err)
		_ = m.srv.Store.UpdateAutoRebuildState(id, inst.FailCount, "error", "读取实例失败: "+err.Error(), m.now(), "", "", 0, "", "")
		return
	}
	if cur.Status != "running" {
		_ = m.srv.Store.UpdateAutoRebuildState(id, inst.FailCount, "idle",
			"实例未运行（"+cur.Status+"），跳过检测", m.now(), "", "", 0, "", "")
		return
	}
	ip := ""
	if len(cur.IPv4) > 0 {
		ip = cur.IPv4[0]
	}
	if ip == "" {
		_ = m.srv.Store.UpdateAutoRebuildState(id, inst.FailCount, "idle", "实例没有公网 IPv4，跳过检测", m.now(), "", "", 0, "", "")
		return
	}
	port := cfg.Port
	if port <= 0 {
		port = DefaultSelfHealPort
	}
	res := m.checkFn(ctx, ip, port)
	switch {
	case res.err != nil:
		// 探测接口自身不可达（网络层失败）：不计入失败次数，避免误判导致误删机。
		m.log.Warn("自愈: 检测出错（不计入失败）", "instance_id", id, "ip", ip, "port", port, "error", res.err)
		_ = m.srv.Store.UpdateAutoRebuildState(id, inst.FailCount, "error", "检测出错: "+res.err.Error(), m.now(), "", "", 0, "", "")
	case res.blocked:
		fails := inst.FailCount + 1
		threshold := cfg.Threshold
		if threshold <= 0 {
			threshold = DefaultSelfHealThreshold
		}
		m.log.Info("自愈: 疑似被墙", "instance_id", id, "ip", ip, "port", port, "fails", fails, "threshold", threshold)
		if fails >= threshold {
			m.triggerRebuild(ctx, cfg, inst, ip, res.detail, fails)
			return
		}
		_ = m.srv.Store.UpdateAutoRebuildState(id, fails, "blocked", res.detail, m.now(), "", "", 0, "", "")
	default:
		if inst.FailCount > 0 {
			m.log.Info("自愈: 恢复正常", "instance_id", id, "ip", ip, "port", port)
		}
		_ = m.srv.Store.UpdateAutoRebuildState(id, 0, "ok", res.detail, m.now(), "", "", 0, "", "")
	}
}

// triggerRebuild 达到阈值后触发删机重建换 IP。重建前检查每日上限：
// 换 IP = 删机重建，只有 DELETE 停计费，没有上限会导致费用失控。
func (m *SelfHealMonitor) triggerRebuild(ctx context.Context, cfg store.SelfHeal, inst store.SelfHealInstance, ip, detail string, fails int) {
	id := inst.InstanceID
	day := time.Now().UTC().Format("2006-01-02")
	used := 0
	if inst.RebuildDay == day {
		used = inst.RebuildsToday
	}
	maxDay := cfg.MaxRebuildPerDay
	if maxDay <= 0 {
		maxDay = 3
	}
	if used >= maxDay {
		m.log.Warn("自愈: 已达每日重建上限", "instance_id", id, "used", used, "max", maxDay)
		_ = m.srv.Store.UpdateAutoRebuildState(id, fails, "capped",
			fmt.Sprintf("今日已重建 %d 次，上限 %d，停止自动换 IP 以免费用失控", used, maxDay), m.now(), "", "", used, day, "")
		return
	}
	pat, err := m.srv.Store.TokenPAT(cfg.UserID, cfg.TokenID)
	if err != nil {
		m.log.Warn("自愈: 取 PAT 失败，暂不重建", "instance_id", id, "error", err)
		return
	}
	taskID, err := m.srv.Tasks.Start(id, m.srv.rebuildScriptFor(id), m.srv.rootPasswordFor(id), pat, "自愈换IP")
	if err != nil {
		if errors.Is(err, ErrBusy) {
			_ = m.srv.Store.UpdateAutoRebuildState(id, fails, "blocked", detail+"；另有重建任务进行中，等待重试", m.now(), "", "", 0, "", "")
			return
		}
		_ = m.srv.Store.UpdateAutoRebuildState(id, fails, "error", "启动重建失败: "+err.Error(), m.now(), "", "", 0, "", "")
		return
	}
	now := m.now()
	// 触发重建：清零失败计数、记录冷却时间与每日计数（运行时状态按实例保存）。
	_ = m.srv.Store.UpdateAutoRebuildState(id, 0, "rebuilding", "被墙，已触发重建换 IP（"+ip+"）", now, now, now, used+1, day, taskID)
	m.log.Info("自愈: 已触发重建", "instance_id", id, "ip", ip, "task_id", taskID)
	go m.awaitRebuild(inst, taskID, ip, inst.LastBlockedAt)
}

func (m *SelfHealMonitor) awaitRebuild(inst store.SelfHealInstance, taskID, oldIP, prevBlockedAt string) {
	for {
		t, err := m.srv.Tasks.Get(taskID)
		if err != nil {
			return
		}
		if t.Status == StatusRunning {
			time.Sleep(5 * time.Second)
			continue
		}
		if t.NewInstanceID > 0 && t.NewInstanceID != inst.InstanceID {
			m.srv.repointInstanceCache(inst.InstanceID, t.NewInstanceID)
		}
		if t.Status == StatusFailed {
			_ = m.srv.Store.UpdateAutoRebuildStateByCache(inst.CacheID, 0, "error", "重建失败: "+t.Err, m.now(), "", "", 0, "", "")
			return
		}
		_ = m.srv.Store.UpdateAutoRebuildStateByCache(inst.CacheID, 0, "idle", "重建完成，等待下一轮检测", m.now(), "", "", 0, "", "")
		newID := t.NewInstanceID
		if newID <= 0 {
			newID = inst.InstanceID
		}
		label := ""
		if cached, ok := m.srv.Store.CachedInstance(newID); ok && cached.Label != "" {
			label = cached.Label
		}
		m.notifyAutoRebuilt(label, newID, oldIP, t.NewIP, prevBlockedAt)
		return
	}
}

// rebuildScriptFor 解析重建时使用的开机脚本。
func (s *Server) rebuildScriptFor(id int) string {
	if script, ok := s.Store.InstanceScript(id); ok && script != "" {
		return script
	}
	return DefaultBootScript
}

// ---------- 国内被墙探测 ----------

// blockCheckResult 是从国内探测实例公网 IP 的结果。
type blockCheckResult struct {
	blocked bool
	detail  string
	err     error
}

// apiBlockCheck 通过国内 ipcheck 接口探测 ip:port 的 TCP 连通性。
func (m *SelfHealMonitor) apiBlockCheck(ctx context.Context, ip string, port int) blockCheckResult {
	u := fmt.Sprintf("%s?host=%s&port=%d&_t=%s",
		m.checkAPI, url.QueryEscape(ip), port,
		strconv.FormatFloat(rand.Float64(), 'f', -1, 64))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return blockCheckResult{err: err}
	}
	req.Header.Set("Origin", "https://www.idcoffer.com")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,zh-TW;q=0.8,zh-HK;q=0.7,en-US;q=0.6,en;q=0.5")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36")
	resp, err := m.client.Do(req)
	if err != nil {
		return blockCheckResult{err: fmt.Errorf("请求检测接口: %w", err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return blockCheckResult{err: fmt.Errorf("检测接口返回 HTTP %d", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return blockCheckResult{err: fmt.Errorf("读取检测接口响应: %w", err)}
	}
	return parseBlockCheck(ip, port, body)
}

// parseBlockCheck 只以 TCP 端口是否可达判定被墙；检测接口自身出错不计入失败。
func parseBlockCheck(ip string, port int, body []byte) blockCheckResult {
	var out struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Ping bool `json:"ping"`
			TCP  bool `json:"tcp"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return blockCheckResult{err: fmt.Errorf("解析检测接口响应: %w", err)}
	}
	if out.Code != 1 {
		return blockCheckResult{err: fmt.Errorf("接口异常: code=%d %s", out.Code, out.Message)}
	}
	if out.Data.TCP {
		return blockCheckResult{detail: fmt.Sprintf("国内探测: 端口 %s:%d 连通", ip, port)}
	}
	return blockCheckResult{
		blocked: true,
		detail:  fmt.Sprintf("国内探测: 端口 %s:%d 不通（ping=%v），疑似被墙", ip, port, out.Data.Ping),
	}
}
