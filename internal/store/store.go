package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver (migration only)

	"linode-panel/internal/linode"
)

// Store persists users, groups, tokens, and agent metadata in a JSON file,
// and keeps login sessions in memory.
type Store struct {
	mu       sync.Mutex
	path     string // JSON 文件路径
	key      []byte
	sessions map[string]session

	// 内存数据
	users          []User
	tokens         []Token
	groups         []Group
	groupPerms     map[int][]string
	instanceConfig map[int]*InstanceConfigRow // keyed by cache_id
	instanceCache  []InstanceCacheRow
	accountConfig  map[int]*AccountConfigRow // keyed by token_id
	ddns           map[int]*DDNSRow          // keyed by cache_id
	cfRow          *CFRow
	meta           map[string]string
	accountOptions map[int]*AccountOptionsSnapshot

	nextUserID  int
	nextTokenID int
	nextGroupID int
	nextCacheID int
}

// session is an in-memory login session keyed by its cookie value.
type session struct {
	userID    int
	expiresAt time.Time
}

// InstanceCacheRow 是 instance_cache 表的内存表示。
type InstanceCacheRow struct {
	CacheID    int    `json:"cache_id"`
	TokenID    int    `json:"token_id"`
	InstanceID int    `json:"instance_id"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	Region     string `json:"region"`
	Type       string `json:"type"`
	Image      string `json:"image"`
	IPV4       string `json:"ipv4"`
	IPV6       string `json:"ipv6"`
	Tags       string `json:"tags"`
	Created    string `json:"created"`
	Updated    string `json:"updated"`
	FetchedAt  string `json:"fetched_at"`
	Alive      int    `json:"alive"`
	Stale      int    `json:"stale"`
}

// Open opens (or creates) the JSON data file at path. On a brand-new file
// it seeds the built-in groups and the admin user, returning the generated
// admin plaintext password (empty when the file already existed).
//
// If an old SQLite .db file exists at path (without .json), it is migrated
// automatically. Secrets are encrypted at rest.
func Open(path string) (*Store, string, error) {
	return OpenWithKey(path, "")
}

func OpenWithKey(path, secretKey string) (*Store, string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, "", fmt.Errorf("创建数据目录: %w", err)
	}
	key, err := resolveSecretKey(path, secretKey)
	if err != nil {
		return nil, "", err
	}

	// 路径约定：.db 结尾视为旧库路径，JSON 数据存为同名 .json。
	jsonPath := path
	dbPath := strings.TrimSuffix(path, ".json") + ".db"
	if strings.HasSuffix(path, ".db") {
		jsonPath = strings.TrimSuffix(path, ".db") + ".json"
		dbPath = path
	}

	s := &Store{
		path:           jsonPath,
		key:            key,
		sessions:       make(map[string]session),
		instanceConfig: make(map[int]*InstanceConfigRow),
		accountConfig:  make(map[int]*AccountConfigRow),
		ddns:           make(map[int]*DDNSRow),
		meta:           make(map[string]string),
		accountOptions: make(map[int]*AccountOptionsSnapshot),
	}

	// 尝试从旧 SQLite .db 迁移
	if err := s.migrateFromSQLite(dbPath, jsonPath); err != nil {
		return nil, "", fmt.Errorf("迁移旧数据库: %w", err)
	}

	// 加载 JSON
	if err := s.loadJSON(jsonPath); err != nil {
		return nil, "", fmt.Errorf("加载 JSON: %w", err)
	}
	s.computeNextIDs()

	adminPwd := ""
	if len(s.users) == 0 && len(s.tokens) == 0 && len(s.groups) == 0 {
		pwd, err := s.seed()
		if err != nil {
			return nil, "", err
		}
		adminPwd = pwd
		delete(s.meta, "__admin_pwd__")
		if err := s.Save(); err != nil {
			return nil, "", err
		}
	}

	// 校验密钥可解密已有密文（换了 --secret-key 时 fail fast）
	if err := s.verifySecretsDecryptableJSON(); err != nil {
		return nil, "", err
	}

	// chmod 0600
	_ = os.Chmod(jsonPath, 0o600)
	return s, adminPwd, nil
}

// computeNextIDs 根据现有数据计算下一个自增 id（新库/手工文件可能缺失）。
func (s *Store) computeNextIDs() {
	for _, u := range s.users {
		if u.ID >= s.nextUserID {
			s.nextUserID = u.ID + 1
		}
	}
	for _, t := range s.tokens {
		if t.ID >= s.nextTokenID {
			s.nextTokenID = t.ID + 1
		}
	}
	for _, g := range s.groups {
		if g.ID >= s.nextGroupID {
			s.nextGroupID = g.ID + 1
		}
	}
	for _, r := range s.instanceCache {
		if r.CacheID >= s.nextCacheID {
			s.nextCacheID = r.CacheID + 1
		}
	}
}

// verifySecretsDecryptableJSON 校验密钥能解开存储的密文。
func (s *Store) verifySecretsDecryptableJSON() error {
	for _, t := range s.tokens {
		if t.Token == "" || !isEncryptedSecret(t.Token) {
			continue
		}
		if _, err := s.decryptSecret(t.Token); err != nil {
			return errors.New("数据加密密钥不匹配：请使用创建数据时的 --secret-key / LINODE_PANEL_SECRET_KEY，或恢复对应的 .key 密钥文件")
		}
	}
	if enc := s.meta["tg_bot_token"]; enc != "" && isEncryptedSecret(enc) {
		if _, err := s.decryptSecret(enc); err != nil {
			return errors.New("数据加密密钥不匹配：请使用创建数据时的 --secret-key / LINODE_PANEL_SECRET_KEY，或恢复对应的 .key 密钥文件")
		}
	}
	return nil
}

// seed 初始化内置组和用户。
func (s *Store) seed() (string, error) {
	// 三组
	s.groups = []Group{
		{ID: 1, Name: "管理员", Perms: []string{PermView, PermPower, PermRebuild, PermScript, PermAdmin}},
		{ID: 2, Name: "只读", Perms: []string{PermView}},
		{ID: 3, Name: "运维", Perms: []string{PermView, PermPower, PermRebuild, PermScript}},
	}
	s.groupPerms = map[int][]string{
		1: {PermView, PermPower, PermRebuild, PermScript, PermAdmin},
		2: {PermView},
		3: {PermView, PermPower, PermRebuild, PermScript},
	}
	s.nextGroupID = 4

	// admin 用户
	pwd, err := randomPassword()
	if err != nil {
		return "", err
	}
	hash, err := HashPassword(pwd)
	if err != nil {
		return "", err
	}
	s.users = []User{{ID: 1, Username: "admin", PwdHash: hash, GroupID: 1}}
	s.nextUserID = 2
	s.nextTokenID = 1

	// 保存明文密码供 Open 返回（调用方负责 Save）
	s.meta["__admin_pwd__"] = pwd
	return pwd, nil
}

func randomPassword() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ===================== 用户 =====================

func (s *Store) Users() []User {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]User, len(s.users))
	copy(out, s.users)
	return out
}

func (s *Store) User(id int) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.ID == id {
			return u, true
		}
	}
	return User{}, false
}

func (s *Store) UserByName(name string) (User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.Username == name {
			return u, true
		}
	}
	return User{}, false
}

func (s *Store) CreateUser(username, password string, groupID int) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.Username == username {
			return User{}, fmt.Errorf("用户名 %s 已存在", username)
		}
	}
	groupOK := false
	for _, g := range s.groups {
		if g.ID == groupID {
			groupOK = true
			break
		}
	}
	if !groupOK {
		return User{}, errors.New("权限组不存在")
	}
	hash, err := HashPassword(password)
	if err != nil {
		return User{}, err
	}
	u := User{ID: s.nextUserID, Username: username, PwdHash: hash, GroupID: groupID}
	s.users = append(s.users, u)
	s.nextUserID++
	_ = s.saveLocked()
	return u, nil
}

func (s *Store) UpdateUser(id, groupID int, newPassword string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, u := range s.users {
		if u.ID == id {
			if newPassword != "" {
				hash, err := HashPassword(newPassword)
				if err != nil {
					return err
				}
				s.users[i].PwdHash = hash
			}
			s.users[i].GroupID = groupID
			_ = s.saveLocked()
			return nil
		}
	}
	return errors.New("用户不存在")
}

func (s *Store) DeleteUser(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, u := range s.users {
		if u.ID != id {
			continue
		}
		// 先收集该用户的令牌 id
		userTokenIDs := map[int]bool{}
		for _, t := range s.tokens {
			if t.UserID == id {
				userTokenIDs[t.ID] = true
			}
		}
		s.users = append(s.users[:i], s.users[i+1:]...)
		// 删除该用户的令牌
		var keepTok []Token
		for _, t := range s.tokens {
			if !userTokenIDs[t.ID] {
				keepTok = append(keepTok, t)
			}
		}
		s.tokens = keepTok
		// 删除其实例缓存行与账号配置
		var keepRows []InstanceCacheRow
		for _, r := range s.instanceCache {
			if !userTokenIDs[r.TokenID] {
				keepRows = append(keepRows, r)
			}
		}
		s.instanceCache = keepRows
		for tokID := range userTokenIDs {
			delete(s.accountConfig, tokID)
		}
		_ = s.saveLocked()
		return nil
	}
	return errors.New("用户不存在")
}

func (s *Store) CheckPassword(username, password string) (User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.Username == username && CheckPasswordHash(u.PwdHash, password) {
			return u, nil
		}
	}
	return User{}, errors.New("用户名或密码错误")
}

// ===================== 令牌 =====================

func (s *Store) TokensOf(userID int) []Token {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Token
	for _, t := range s.tokens {
		if t.UserID == userID {
			tt := t
			if tt.Token != "" && isEncryptedSecret(tt.Token) {
				if pt, err := s.decryptSecret(tt.Token); err == nil {
					tt.Token = pt
				}
			}
			out = append(out, tt)
		}
	}
	return out
}

func (s *Store) AddToken(userID int, label, token string) (Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	found := false
	for _, u := range s.users {
		if u.ID == userID {
			found = true
			break
		}
	}
	if !found {
		return Token{}, errors.New("用户不存在")
	}
	enc, err := s.encryptSecret(token)
	if err != nil {
		return Token{}, err
	}
	t := Token{ID: s.nextTokenID, UserID: userID, Label: label, Token: enc}
	s.tokens = append(s.tokens, t)
	s.nextTokenID++
	_ = s.saveLocked()
	// 返回明文（存储的是密文）
	return Token{ID: t.ID, UserID: t.UserID, Label: t.Label, Token: token}, nil
}

func (s *Store) SetTokenAgent(userID, tokenID, agentID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.tokens {
		if t.ID == tokenID && t.UserID == userID {
			s.tokens[i].AgentID = agentID
			_ = s.saveLocked()
			return nil
		}
	}
	return errors.New("令牌不存在")
}

func (s *Store) UpdateTokenLabel(userID, tokenID int, newLabel string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.tokens {
		if t.ID == tokenID && t.UserID == userID {
			s.tokens[i].Label = newLabel
			_ = s.saveLocked()
			return nil
		}
	}
	return errors.New("令牌不存在")
}

func (s *Store) DeleteToken(userID, tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, t := range s.tokens {
		if t.ID == tokenID && t.UserID == userID {
			s.tokens = append(s.tokens[:i], s.tokens[i+1:]...)
			// 清理关联的实例缓存和配置
			var keep []InstanceCacheRow
			for _, r := range s.instanceCache {
				if r.TokenID != tokenID {
					keep = append(keep, r)
				}
			}
			s.instanceCache = keep
			delete(s.accountConfig, tokenID)
			_ = s.saveLocked()
			return nil
		}
	}
	return errors.New("令牌不存在")
}

func (s *Store) TokenPAT(userID, tokenID int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.tokens {
		if t.ID == tokenID && t.UserID == userID {
			return s.decryptSecret(t.Token)
		}
	}
	return "", errors.New("令牌不存在")
}

// ===================== 权限组 =====================

func (s *Store) Groups() []Group {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Group, len(s.groups))
	copy(out, s.groups)
	return out
}

func (s *Store) Group(id int) (Group, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.groups {
		if g.ID == id {
			return g, true
		}
	}
	return Group{}, false
}

func (s *Store) CreateGroup(name string, perms []string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.groups {
		if g.Name == name {
			return Group{}, errors.New("组名已存在")
		}
	}
	if !validPerms(perms) {
		return Group{}, errors.New("未知权限")
	}
	g := Group{ID: s.nextGroupID, Name: name, Perms: perms}
	s.groups = append(s.groups, g)
	s.groupPerms[g.ID] = perms
	s.nextGroupID++
	_ = s.saveLocked()
	return g, nil
}

func (s *Store) UpdateGroup(id int, name string, perms []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, g := range s.groups {
		if g.ID == id {
			s.groups[i].Name = name
			s.groups[i].Perms = perms
			s.groupPerms[id] = perms
			_ = s.saveLocked()
			return nil
		}
	}
	return errors.New("组不存在")
}

func (s *Store) DeleteGroup(id int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, g := range s.groups {
		if g.ID != id {
			continue
		}
		// 被用户引用时拒绝删除
		for _, u := range s.users {
			if u.GroupID == id {
				return errors.New("组仍被用户引用")
			}
		}
		s.groups = append(s.groups[:i], s.groups[i+1:]...)
		delete(s.groupPerms, id)
		_ = s.saveLocked()
		return nil
	}
	return errors.New("组不存在")
}

// ===================== 会话 =====================

func (s *Store) NewSession(userID int, ttl time.Duration) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	s.sessions[token] = session{userID: userID, expiresAt: time.Now().Add(ttl)}
	return token
}

func (s *Store) SessionUser(cookieValue string) (User, bool) {
	s.mu.Lock()
	sess, ok := s.sessions[cookieValue]
	s.mu.Unlock()
	if !ok {
		return User{}, false
	}
	if time.Now().After(sess.expiresAt) {
		s.mu.Lock()
		delete(s.sessions, cookieValue)
		s.mu.Unlock()
		return User{}, false
	}
	return s.User(sess.userID)
}

func (s *Store) DropSession(cookieValue string) {
	s.mu.Lock()
	delete(s.sessions, cookieValue)
	s.mu.Unlock()
}

func (s *Store) PermsOf(userID int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range s.users {
		if u.ID == userID {
			perms := s.groupPerms[u.GroupID]
			out := make([]string, len(perms))
			copy(out, perms)
			return out
		}
	}
	return nil
}

// ===================== 注册码 / 自代理名 =====================

func (s *Store) RegCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, _ := s.decryptSecret(s.meta["reg_code"])
	return v
}

func (s *Store) SetRegCode(code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enc, err := s.encryptSecret(code)
	if err != nil {
		return err
	}
	s.meta["reg_code"] = enc
	_ = s.saveLocked()
	return nil
}

func (s *Store) SelfAgentName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta["self_agent_name"]
}

func (s *Store) SetSelfAgentName(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meta["self_agent_name"] = name
	_ = s.saveLocked()
	return nil
}

// ===================== 实例脚本 / root 密码 =====================

func (s *Store) cacheIDForInstance(instanceID int, ensure bool) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cacheIDForInstanceLocked(instanceID, ensure)
}

func (s *Store) cacheIDForInstanceLocked(instanceID int, ensure bool) (int, bool, error) {
	for _, r := range s.instanceCache {
		if r.InstanceID == instanceID {
			return r.CacheID, true, nil
		}
	}
	if !ensure {
		return 0, false, nil
	}
	// 创建 anchor 行（id = 现有最大 + 1）
	maxCacheID := 0
	for _, r := range s.instanceCache {
		if r.CacheID > maxCacheID {
			maxCacheID = r.CacheID
		}
	}
	s.nextCacheID = maxCacheID + 1
	row := InstanceCacheRow{CacheID: s.nextCacheID, TokenID: 0, InstanceID: instanceID, FetchedAt: "", Alive: 1}
	s.instanceCache = append(s.instanceCache, row)
	s.nextCacheID++
	return row.CacheID, true, nil
}

func (s *Store) InstanceScript(instanceID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, _ := s.cacheIDForInstanceLocked(instanceID, false)
	if !ok {
		return "", false
	}
	_ = cacheID
	row := s.instanceConfig[cacheID]
	if row == nil || row.HasScript == 0 {
		return "", false
	}
	return row.Script, true
}

func (s *Store) InstanceScriptForCacheID(cacheID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.instanceConfig[cacheID]
	if row == nil || row.HasScript == 0 {
		return "", false
	}
	return row.Script, true
}

func (s *Store) SetInstanceScript(instanceID int, script string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, _, err := s.cacheIDForInstanceLocked(instanceID, true)
	if err != nil {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row == nil {
		row = &InstanceConfigRow{CacheID: cacheID}
		s.instanceConfig[cacheID] = row
	}
	row.Script = script
	row.HasScript = 1
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteInstanceScript(instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row != nil {
		row.HasScript = 0
		row.Script = ""
		_ = s.saveLocked()
	}
	return nil
}

func (s *Store) InstanceScriptIDs() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for _, row := range s.instanceConfig {
		if row.HasScript != 0 {
			// 返回实例 id 而非 cache id
			for _, r := range s.instanceCache {
				if r.CacheID == row.CacheID {
					ids = append(ids, r.InstanceID)
					break
				}
			}
		}
	}
	return ids
}

func (s *Store) InstanceRootPassword(instanceID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, _ := s.cacheIDForInstanceLocked(instanceID, false)
	if !ok {
		return "", false
	}
	row := s.instanceConfig[cacheID]
	if row == nil || row.HasPassword == 0 {
		return "", false
	}
	plain, err := s.decryptSecret(row.Password)
	if err != nil {
		return "", false
	}
	return plain, true
}

func (s *Store) InstanceRootPasswordForCacheID(cacheID int) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.instanceConfig[cacheID]
	if row == nil || row.HasPassword == 0 {
		return "", false
	}
	plain, err := s.decryptSecret(row.Password)
	if err != nil {
		return "", false
	}
	return plain, true
}

func (s *Store) InstanceRootPasswordConfigured(instanceID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, _, _ := s.cacheIDForInstanceLocked(instanceID, false)
	_ = cacheID
	row := s.instanceConfig[cacheID]
	return row != nil && row.HasPassword != 0
}

func (s *Store) SetInstanceRootPassword(instanceID int, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, _, err := s.cacheIDForInstanceLocked(instanceID, true)
	if err != nil {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row == nil {
		row = &InstanceConfigRow{CacheID: cacheID}
		s.instanceConfig[cacheID] = row
	}
	enc, err := s.encryptSecret(password)
	if err != nil {
		return err
	}
	row.Password = enc
	row.HasPassword = 1
	row.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	_ = s.saveLocked()
	return nil
}

func (s *Store) DeleteInstanceRootPassword(instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cacheID, ok, err := s.cacheIDForInstanceLocked(instanceID, false)
	if err != nil || !ok {
		return err
	}
	row := s.instanceConfig[cacheID]
	if row != nil {
		row.HasPassword = 0
		row.Password = ""
		_ = s.saveLocked()
	}
	return nil
}

// ===================== 实例缓存 =====================

func (s *Store) CacheInstances(tokenID int, insts []linode.Instance) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 保留该 token 的旧行（按 instance_id 复用稳定 cache_id），
	// 只移除该 token 下已不在上游列表里的行。
	seen := make(map[int]bool, len(insts))
	var keep []InstanceCacheRow
	for _, r := range s.instanceCache {
		if r.TokenID != tokenID {
			keep = append(keep, r)
			continue
		}
		matched := false
		for _, inst := range insts {
			if r.InstanceID == inst.ID {
				seen[inst.ID] = true
				ipv4, _ := json.Marshal(inst.IPv4)
				tags, _ := json.Marshal(inst.Tags)
				r.Label = inst.Label
				r.Status = inst.Status
				r.Region = inst.Region
				r.Type = inst.Type
				r.Image = inst.Image
				r.IPV4 = string(ipv4)
				r.IPV6 = inst.IPv6
				r.Tags = string(tags)
				r.Created = inst.Created
				r.Updated = inst.Updated
				r.FetchedAt = time.Now().UTC().Format(time.RFC3339)
				r.Alive = 1
				r.Stale = 0
				keep = append(keep, r)
				matched = true
				break
			}
		}
		if !matched {
			// 上游列表里已消失：保留行但标记为缺失
			r.Alive = 0
			keep = append(keep, r)
		}
	}
	// 新行 id = 现有最大 id + 1（防止 nextCacheID 未初始化）
	maxCacheID := 0
	for _, r := range keep {
		if r.CacheID > maxCacheID {
			maxCacheID = r.CacheID
		}
	}
	s.nextCacheID = maxCacheID + 1
	for _, inst := range insts {
		if seen[inst.ID] {
			continue
		}
		ipv4, _ := json.Marshal(inst.IPv4)
		tags, _ := json.Marshal(inst.Tags)
		row := InstanceCacheRow{
			CacheID:    s.nextCacheID,
			TokenID:    tokenID,
			InstanceID: inst.ID,
			Label:      inst.Label,
			Status:     inst.Status,
			Region:     inst.Region,
			Type:       inst.Type,
			Image:      inst.Image,
			IPV4:       string(ipv4),
			IPV6:       inst.IPv6,
			Tags:       string(tags),
			Created:    inst.Created,
			Updated:    inst.Updated,
			FetchedAt:  time.Now().UTC().Format(time.RFC3339),
			Alive:      1,
		}
		keep = append(keep, row)
		s.nextCacheID++
	}
	s.instanceCache = keep
	_ = s.saveLocked()
	return nil
}

func (s *Store) CachedInstances(tokenID int) []linode.Instance {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []linode.Instance
	for _, r := range s.instanceCache {
		if r.TokenID == tokenID && r.Alive != 0 {
			inst := r.toInstance()
			out = append(out, inst)
		}
	}
	return out
}

func (s *Store) CachedInstanceRows(tokenID int) []CachedInstanceRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []CachedInstanceRow
	for _, r := range s.instanceCache {
		if r.TokenID == tokenID {
			out = append(out, CachedInstanceRow{CacheID: r.CacheID, Instance: r.toInstance(), Alive: r.Alive != 0})
		}
	}
	// alive first
	for i, a := range out {
		if !a.Alive {
			out = append(out[:i], out[i+1:]...)
			out = append([]CachedInstanceRow{a}, out...)
			break
		}
	}
	return out
}

func (s *Store) InstanceCacheRow(tokenID, instanceID int) (CachedInstanceRow, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.instanceCache {
		if r.TokenID == tokenID && r.InstanceID == instanceID {
			return CachedInstanceRow{CacheID: r.CacheID, Instance: r.toInstance(), Alive: r.Alive != 0}, true
		}
	}
	return CachedInstanceRow{}, false
}

func (s *Store) CachedInstance(instanceID int) (linode.Instance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.instanceCache {
		if r.InstanceID == instanceID {
			// dead anchor 也返回：重建需要按最后已知规格恢复
			return r.toInstance(), true
		}
	}
	return linode.Instance{}, false
}

func (s *Store) InstanceCacheStale(tokenID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.instanceCache {
		if r.TokenID == tokenID {
			if r.Stale != 0 {
				return true
			}
			t, err := time.Parse(time.RFC3339, r.FetchedAt)
			if err == nil && time.Since(t) > 10*time.Minute {
				return true
			}
		}
	}
	return false
}

func (s *Store) InvalidateInstanceCache(tokenID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.instanceCache {
		if r.TokenID == tokenID {
			s.instanceCache[i].Stale = 1
		}
	}
	_ = s.saveLocked()
	return nil
}

func (s *Store) MarkInstanceMissing(tokenID, instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.instanceCache {
		// anchor（TokenID=0）也按实例 id 标记
		if r.InstanceID == instanceID &&
			(r.TokenID == 0 || tokenID == 0 || r.TokenID == tokenID) {
			s.instanceCache[i].Alive = 0
			_ = s.saveLocked()
			return nil
		}
	}
	return nil
}

func (s *Store) DeleteInstanceCache(tokenID, instanceID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keep []InstanceCacheRow
	for _, r := range s.instanceCache {
		if !(r.TokenID == tokenID && r.InstanceID == instanceID) {
			keep = append(keep, r)
		}
	}
	s.instanceCache = keep
	_ = s.saveLocked()
	return nil
}

func (s *Store) MigrateInstanceCache(cacheID, targetTokenID int, inst linode.Instance) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 找到源行（按 cache_id），原地 repoint：同 cache_id 指向新实例 + 新账号。
	found := false
	for i, r := range s.instanceCache {
		if r.CacheID != cacheID {
			continue
		}
		found = true
		ipv4, _ := json.Marshal(inst.IPv4)
		tags, _ := json.Marshal(inst.Tags)
		s.instanceCache[i].TokenID = targetTokenID
		s.instanceCache[i].InstanceID = inst.ID
		s.instanceCache[i].Label = inst.Label
		s.instanceCache[i].Status = inst.Status
		s.instanceCache[i].Region = inst.Region
		s.instanceCache[i].Type = inst.Type
		s.instanceCache[i].Image = inst.Image
		s.instanceCache[i].IPV4 = string(ipv4)
		s.instanceCache[i].IPV6 = inst.IPv6
		s.instanceCache[i].Tags = string(tags)
		s.instanceCache[i].Created = inst.Created
		s.instanceCache[i].Updated = inst.Updated
		s.instanceCache[i].FetchedAt = time.Now().UTC().Format(time.RFC3339)
		s.instanceCache[i].Alive = 1
		// 实例级配置跟随同一 cache_id（脚本/密码/自动重建）
		if cfg := s.instanceConfig[cacheID]; cfg != nil {
			cfg.TokenID = targetTokenID
		}
		// DDNS 配置同样跟随同一 cache_id（无需复制）
		// 目标账号没有自愈配置时复制源账号的
		if s.accountConfig[targetTokenID] == nil && s.accountConfig[r.TokenID] != nil {
			cp := *s.accountConfig[r.TokenID]
			cp.TokenID = targetTokenID
			s.accountConfig[targetTokenID] = &cp
		}
		break
	}
	if !found {
		return errors.New("缓存行不存在")
	}
	_ = s.saveLocked()
	return nil
}

func (s *Store) UpsertInstanceCache(tokenID int, inst linode.Instance) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, r := range s.instanceCache {
		if r.TokenID == tokenID && r.InstanceID == inst.ID {
			ipv4, _ := json.Marshal(inst.IPv4)
			tags, _ := json.Marshal(inst.Tags)
			s.instanceCache[i].Label = inst.Label
			s.instanceCache[i].Status = inst.Status
			s.instanceCache[i].Region = inst.Region
			s.instanceCache[i].Type = inst.Type
			s.instanceCache[i].Image = inst.Image
			s.instanceCache[i].IPV4 = string(ipv4)
			s.instanceCache[i].IPV6 = inst.IPv6
			s.instanceCache[i].Tags = string(tags)
			s.instanceCache[i].Created = inst.Created
			s.instanceCache[i].Updated = inst.Updated
			s.instanceCache[i].FetchedAt = time.Now().UTC().Format(time.RFC3339)
			s.instanceCache[i].Alive = 1
			_ = s.saveLocked()
			return nil
		}
	}
	// 新行（id = 现有最大 + 1）
	maxCacheID := 0
	for _, r := range s.instanceCache {
		if r.CacheID > maxCacheID {
			maxCacheID = r.CacheID
		}
	}
	s.nextCacheID = maxCacheID + 1
	ipv4, _ := json.Marshal(inst.IPv4)
	tags, _ := json.Marshal(inst.Tags)
	row := InstanceCacheRow{
		CacheID: s.nextCacheID, TokenID: tokenID, InstanceID: inst.ID,
		Label: inst.Label, Status: inst.Status, Region: inst.Region,
		Type: inst.Type, Image: inst.Image, IPV4: string(ipv4), IPV6: inst.IPv6,
		Tags: string(tags), Created: inst.Created, Updated: inst.Updated,
		FetchedAt: time.Now().UTC().Format(time.RFC3339), Alive: 1,
	}
	s.instanceCache = append(s.instanceCache, row)
	s.nextCacheID++
	_ = s.saveLocked()
	return nil
}

func (s *Store) RepointInstanceCache(oldID, newID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 找到要 repoint 的行并记住其 token
	repointed := false
	srcToken := 0
	for _, r := range s.instanceCache {
		if r.InstanceID == oldID && r.Alive != 0 {
			repointed = true
			srcToken = r.TokenID
			break
		}
	}
	if !repointed {
		return errors.New("缓存行不存在")
	}
	// repoint 旧行，并删除同 token 下指向 newID 的重复行（合并）
	var keep []InstanceCacheRow
	for _, r := range s.instanceCache {
		if r.InstanceID == oldID && r.Alive != 0 {
			r.InstanceID = newID
			keep = append(keep, r)
			continue
		}
		if r.TokenID == srcToken && r.InstanceID == newID && r.Alive != 0 {
			continue // 重复行，丢弃
		}
		keep = append(keep, r)
	}
	s.instanceCache = keep
	_ = s.saveLocked()
	return nil
}

// toInstance 将 InstanceCacheRow 转为 linode.Instance。
func (r InstanceCacheRow) toInstance() linode.Instance {
	inst := linode.Instance{
		ID:      r.InstanceID,
		Label:   r.Label,
		Status:  r.Status,
		Region:  r.Region,
		Type:    r.Type,
		Image:   r.Image,
		IPv6:    r.IPV6,
		Created: r.Created,
		Updated: r.Updated,
	}
	_ = json.Unmarshal([]byte(r.IPV4), &inst.IPv4)
	_ = json.Unmarshal([]byte(r.Tags), &inst.Tags)
	if inst.IPv4 == nil {
		inst.IPv4 = []string{}
	}
	if inst.Tags == nil {
		inst.Tags = []string{}
	}
	return inst
}

// CachedInstanceRow 是实例快照的行视图。
type CachedInstanceRow struct {
	CacheID  int
	Instance linode.Instance
	Alive    bool
}

// AccountOptionsSnapshot 是 /api/account/options 的缓存快照。
type AccountOptionsSnapshot struct {
	Regions []linode.Region     `json:"regions"`
	Types   []linode.LinodeType `json:"types"`
	Images  []linode.Image      `json:"images"`
}

func (s *Store) CacheAccountOptions(tokenID int, snap *AccountOptionsSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountOptions[tokenID] = snap
	_ = s.saveLocked()
	return nil
}

func (s *Store) CachedAccountOptions(tokenID int) *AccountOptionsSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accountOptions[tokenID]
}

// HashPassword / CheckPasswordHash 包级函数。
func HashPassword(p string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(p), bcrypt.DefaultCost)
	return string(b), err
}

func CheckPasswordHash(hash, p string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(p)) == nil
}

// validPerms reports whether all permission names are known.
func validPerms(perms []string) bool {
	valid := map[string]bool{}
	for _, p := range ValidPerms() {
		valid[p] = true
	}
	for _, p := range perms {
		if !valid[p] {
			return false
		}
	}
	return true
}

// InstanceOwnedByToken 判断实例是否属于某 token（按实例缓存行的 token 归属）。
func (s *Store) InstanceOwnedByToken(instanceID, tokenID int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.instanceCache {
		if r.InstanceID == instanceID && r.TokenID == tokenID && r.Alive != 0 {
			return true
		}
	}
	return false
}
