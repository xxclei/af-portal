# af-portal

af 的云原生个人主页（`home`）与常用工具箱（`tool`）——由单一仓库托管、通过双 Kubernetes Namespace 与双 Argo CD Application 独立部署的无状态 Go 1.25 Web 服务。

## 集群拓扑与路由规划

共用集群公网入口 `http://47.108.56.177`（`k8s-1` `ingress-nginx`）：

| Namespace | 服务 | 路径前缀 | 说明 |
| :--- | :--- | :--- | :--- |
| `home` | `home` | `/` | af 的个人博客主页（含 `/games` 与 `/tool` 模块入口卡片、内嵌 Markdown 文章与 `/api/posts`） |
| `tool` | `tool` | `/tool`（`/tools` 301 跳转） | af 常用工具箱（JSON、Base64/URL、时间戳、UUID/密码/SHA-256、正则、Diff、JWT、颜色转换） |
| `game` | 见 `distributed-game-server` | `/games` `/play` `/login` `/ws` ... | 原分布式联机游戏平台 |

## 本地运行与测试

```bash
# 运行全部单元测试（含竞态检测）
go test -race ./...

# 本地启动个人博客主页（默认 http://127.0.0.1:8080）
go run ./cmd/home

# 本地启动常用工具箱（默认 http://127.0.0.1:8081/tool）
go run ./cmd/tool
```

## 新增博客文章

在 `internal/home/content/posts/` 下新增 `.md` 文件（顶部带 `title / slug / date / summary / tags / pinned` frontmatter），推送至 `main` 后 CI/CD 将自动构建镜像并由 Argo CD 滚动上线。

## 首次上线到集群（一次性操作）

1. 在 GitHub 仓库 **Settings → Secrets and variables → Actions** 中配置与游戏仓库相同的三个 Secret：
   - `REGISTRY_SSH_HOST`
   - `REGISTRY_SSH_USER`
   - `REGISTRY_SSH_KEY`
2. 在 GitHub Actions 手动运行一次 **Go CI**（`Run workflow`），将 `af-home` 与 `af-tool` 镜像推入 `10.10.0.13:5000` 并自动回写 `deploy/k8s/*/deployment.yaml` 的镜像标签。
3. 在控制节点 `k8s-a` 注册两个 Argo CD Application：
   ```bash
   kubectl apply -f deploy/argocd/home-app.yaml
   kubectl apply -f deploy/argocd/tool-app.yaml
   ```
4. 确保 `distributed-game-server` 已合并根路径让出改动（`game-gateway` 不再占用兜底 `/`、游戏门户走 `/games`），避免与 `home-gateway` 的 `/` 冲突。
