# AGENTS.md — linode-panel

Go 单二进制 Web 面板，管理 Linode 实例（列表/开关机/删机重建/开机脚本/被墙自愈），前端 React+Vite 内嵌。全部注释、UI、提交信息均为中文。

## 常用命令

```bash
# 后端
go vet ./...
go test ./...
go build -o linode-panel .

# 前端（产物输出到 web/，由 Go //go:embed 内嵌）
cd frontend && npm install && npm run build && cd ..
cd frontend && npm run lint && npm test   # eslint + vitest
cd frontend && npm run dev                # 开发服务器，/api 代理到 127.0.0.1:8787
```

## 架构要点

- **两个 main 包**：根目录是面板；`cmd/agent/` 是独立远程 Agent 二进制（用注册码注册、长轮询领命令，本地执行 Linode 操作）。改 Agent 逻辑时注意面板侧有对称的「本地面板 Agent」实现（`internal/api/localagent.go`）。
- **API 路由是冻结契约**（`internal/api/server.go` 的 `Handler()`）：改 JSON 形状必须同步改 `frontend/src/api.js`，三者（api / 前端 / `internal/linode`）需一致。
- **`web/` 是提交进仓库的前端构建产物**：改前端后必须 `npm run build` 并 `git add web`，否则 `release.yml` 发布的二进制带旧 UI（Docker 镜像不受影响，构建时会重建前端）。
- **store（`internal/store/`）**：SQLite（modernc 纯 Go 驱动，无 CGO），单连接（`MaxOpenConns(1)` 避免 SQLITE_BUSY）；PAT/root 密码/注册码 AES-256-GCM 加密入库。Schema 迁移在 `store.go` 的 `migrate()`，旧库补列走 `ensure*Column` 辅助函数。
- **实例稳定标识**：`instance_cache` 表自增 `id` 是面板内实例标识，删机重建只更新该行的 `instance_id`，配置（脚本/密码/自愈/替换）自动跟随新实例——不要把配置按 Linode instance_id 关联。
- **开机脚本经 Lish/Weblish 串口控制台执行**（`internal/lish/`），不依赖 SSH/公网 IP；脚本内容以 root 运行，只放可信内容。
- **面板默认把自己注册为 Agent**（`--self-agent` 默认 true，名称「本地面板」可重命名持久化）；远程 Agent 才需要注册码。

## 前端开发

- 写页面前先读 `DESIGN.md`（Apple 极简风格、90/10 配色、Geist+Noto Sans SC、4px 网格）；写完必须用真实浏览器验收渲染。
- 按意图显示控件：行内次要按钮悬停/聚焦才出现。

## 测试约定

- Go 测试用 `internal/api/testutil_test.go` 的 `testServer`：临时目录 SQLite + fake Linode API（`fakeAPI`），无需外部服务；`requireAuth` 走真实登录拿 session cookie。
- 前端测试 vitest（`src/**/__tests__/`），eslint 关闭了 prop-types 与 set-state-in-effect（数据加载 effect 模式是既定写法）。

## 运行与发布

- 默认监听 `127.0.0.1:8787`；`--state` 默认 `db/state.db`（相对工作目录，README 中 `~/.config/...` 已过时，以代码为准）。首次启动打印随机 admin 密码。
- 发布：push `v*` tag 触发 `release.yml`（二进制，用已提交 `web/`）与 `docker.yml`（GHCR 镜像，构建时重建前端）；`install.sh` 是一键 systemd 安装。
- `.codegraph/` 已索引：先用 `codegraph_explore` 定位代码再读文件。
