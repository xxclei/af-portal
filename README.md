# af-portal

af 的云原生个人主页（`home`）、常用工具箱（`tool`）与 BOSS 直聘求职助手（`job`）——由单一仓库托管、通过多 Kubernetes Namespace 与独立 Argo CD Application 隔离部署的 Go 1.25 Web 服务，并附带本机 Chrome 扩展 `extension/boss-companion`。

## 集群拓扑与路由规划

共用集群公网入口 `http://47.108.56.177`（`k8s-1` `ingress-nginx`）：

| Namespace | 服务 | 路径前缀 | 说明 |
| :--- | :--- | :--- | :--- |
| `home` | `home` | `/` | af 的个人博客主页（含 `/games`、`/tool`、`/job` 模块入口卡片与内嵌 Markdown 文章） |
| `tool` | `tool` | `/tool`（`/tools` 301 跳转） | af 常用工具箱（8 款本地零延迟开发工具） |
| `job` | `job` | `/job` | BOSS 直聘求职助手云端看板（MySQL 持久化、已沟通/已交换/约面追踪、AI 简历打分、受控投递队列与风控熔断） |
| `game` | 见 `distributed-game-server` | `/games` `/play` `/login` `/ws` ... | 原分布式联机游戏平台 |

## 本地运行与测试

```bash
# 运行全部单元测试
go test -v -count=1 ./...

# 1. 本地启动个人博客主页 (http://127.0.0.1:8080)
go run ./cmd/home

# 2. 本地启动常用工具箱 (http://127.0.0.1:8081/tool)
go run ./cmd/tool

# 3. 本地启动求职助手看板 (http://127.0.0.1:8082/job，未配 MYSQL_DSN 时自动使用内存模式)
go run ./cmd/job
```

## 本机 Chrome 扩展使用（BOSS 直聘采集 + 受控投递）

1. 在 Chrome 打开 `chrome://extensions`，打开右上角「开发者模式」；
2. 点击「加载已解压的扩展程序」，选择本仓库下的 `extension/boss-companion` 目录；
3. 点击浏览器右上角扩展图标，填入云端看板地址（如 `http://47.108.56.177` 或本地 `http://127.0.0.1:8082`）与 `JOB_API_TOKEN`；
4. 在已正常登录的 BOSS 直聘网页上：
   - 浏览推荐/搜索岗位页 → 点 **「同步本页岗位/JD」**；
   - 打开「沟通」或「面试」页 → 点 **「同步沟通/交换/约面」**；
   - 在云端 `/job` 看板查看 AI 打分并勾选心仪岗位加入队列 → 点 **「执行已审批投递队列」**（随机 15–35 秒低频执行，遇滑块/验证码立刻熔断暂停交由人工处理，绝不绕过验证，BOSS Cookie 永不上传云端）。

## 集群首次上线步骤

1. 确保 GitHub 仓库已配置 `REGISTRY_SSH_HOST` / `REGISTRY_SSH_USER` / `REGISTRY_SSH_KEY` Secrets，推送 `.github/workflows/go-ci.yml` 触发 `af-home` / `af-tool` / `af-job` 镜像推送与 `gitops-bump`。
2. 在 `k8s-4` MySQL 创建 `af_job` 数据库与最小权限用户，并在 `k8s-a` 创建 `job` Namespace 下的 Secret `job-secret`（包含 `MYSQL_DSN`、`JOB_ADMIN_PASSWORD`、`JOB_API_TOKEN`，可选 `LLM_BASE_URL` / `LLM_API_KEY` / `LLM_MODEL` / `NOTIFY_WEBHOOK_URL`）。
3. 在 `k8s-a` 注册三个 Argo CD Application：
   ```bash
   kubectl apply -f deploy/argocd/home-app.yaml
   kubectl apply -f deploy/argocd/tool-app.yaml
   kubectl apply -f deploy/argocd/job-app.yaml
   ```
