// Package cf 是 Cloudflare DNS API 客户端（DDNS 同步用）。
//
// 鉴权二选一：
//   - Email + Global API Key：X-Auth-Email / X-Auth-Key 头
//   - Scoped API Token：Authorization: Bearer <token>（邮箱留空时自动判定）
package cf

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

const baseURL = "https://api.cloudflare.com/client/v4"

// Client 是 Cloudflare API 客户端。
type Client struct {
	Email string
	Key   string // Global API Key 或 scoped Token
}

// New 构造客户端。email 为空时把 Key 当作 scoped Token（Bearer）。
func New(email, key string) *Client {
	return &Client{Email: email, Key: key}
}

func (c *Client) auth(req *http.Request) {
	if c.Email == "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	} else {
		req.Header.Set("X-Auth-Email", c.Email)
		req.Header.Set("X-Auth-Key", c.Key)
	}
}

// do 发请求并解析 Cloudflare 的 {success, result, errors} 包装。
func (c *Client) do(method, path string, body any) (map[string]any, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, baseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	c.auth(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("Cloudflare 响应解析失败: %s", truncate(string(raw), 200))
	}
	if resp.StatusCode >= 300 || out["success"] != true {
		msg := "Cloudflare API 错误"
		if errs, ok := out["errors"].([]any); ok && len(errs) > 0 {
			if m, ok := errs[0].(map[string]any)["message"].(string); ok && m != "" {
				msg = m
			}
		}
		return nil, fmt.Errorf("%s（HTTP %d）", msg, resp.StatusCode)
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Zone 是一个 Cloudflare 域名区。
type Zone struct {
	ID   string
	Name string
}

// ListZones 列出账号下的所有域名区（DDNS 配置下拉用）。
func (c *Client) ListZones() ([]Zone, error) {
	out, err := c.do("GET", "/zones", nil)
	if err != nil {
		return nil, err
	}
	arr, _ := out["result"].([]any)
	zones := make([]Zone, 0, len(arr))
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		zones = append(zones, Zone{
			ID:   str(m["id"]),
			Name: str(m["name"]),
		})
	}
	return zones, nil
}

// Record 是 Cloudflare DNS 记录（归一化）。
type Record struct {
	ID      string
	Name    string
	Content string
	TTL     int
	Proxied bool
}

// findRecord 按主机名查 A 记录。
func (c *Client) findRecord(zoneID, name string) (*Record, error) {
	q := url.Values{}
	q.Set("type", "A")
	q.Set("name", name)
	out, err := c.do("GET", "/zones/"+url.PathEscape(zoneID)+"/dns_records?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	arr, _ := out["result"].([]any)
	if len(arr) == 0 {
		return nil, nil
	}
	m, _ := arr[0].(map[string]any)
	return &Record{
		ID:      str(m["id"]),
		Name:    str(m["name"]),
		Content: str(m["content"]),
		TTL:     num(m["ttl"]),
		Proxied: m["proxied"] == true,
	}, nil
}

// UpsertRecord 按主机名 upsert A 记录：存在则 PUT，不存在则 POST。
// 返回最终生效的记录内容（用于确认同步结果）。
func (c *Client) UpsertRecord(zoneID, name, ip string, ttl int, proxied bool) (string, error) {
	if ttl < 1 {
		ttl = 1 // Cloudflare ttl=1 表示 Auto
	}
	body := map[string]any{
		"type": "A", "name": name, "content": ip, "ttl": ttl, "proxied": proxied,
	}
	existing, err := c.findRecord(zoneID, name)
	if err != nil {
		return "", err
	}
	if existing != nil && existing.Content == ip && existing.TTL == ttl && existing.Proxied == proxied {
		return ip, nil // 已一致，零 API 写
	}
	if existing != nil {
		if _, err := c.do("PUT", "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(existing.ID), body); err != nil {
			return "", err
		}
		return ip, nil
	}
	if _, err := c.do("POST", "/zones/"+url.PathEscape(zoneID)+"/dns_records", body); err != nil {
		return "", err
	}
	return ip, nil
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case string:
		var f float64
		fmt.Sscanf(n, "%f", &f)
		return int(f)
	}
	return 0
}
