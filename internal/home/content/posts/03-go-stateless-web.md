---
title: 用纯标准库 Go + scratch 打造 10MB 以内的无状态 Web 服务
slug: go-stateless-web
date: 2026-12-18
summary: 分享为什么个人站点和在线工具箱非常适合用零外部依赖的 Go 服务实现：秒级构建、低内存占用、内置优雅排空与 Prometheus 指标。
tags: Go, CloudNative, 工程实践
pinned: false
---

在 2C2G 节点组成的轻量 K8s 集群里，**内存就是最宝贵的资源**。相比为纯内容站和工具箱引入沉重的后端框架或 CMS 数据库，纯 Go 标准库方案简洁得多。

## 核心工程规范

本仓库的 `home` 和 `tool` 两个微服务遵循同一套云原生基线：

- **零外部 Go 依赖**：仅使用 Go 1.25 标准库（`net/http` 路由模式、`embed.FS`、`html/template`、`log/slog`），`go build` 几乎瞬间完成。
- **两阶段优雅退出**：收到 `SIGTERM` 时先将 `/ready` 切换为 `503`，等待 `DRAIN_DELAY` 让 `ingress-nginx` 和 `kube-proxy` 摘除端点后再关闭连接，保证滚动更新零 502。
- **最小攻击面容器**：多阶段编译到 `FROM scratch`，以非 root 用户 `65532:65532` 运行，并启用 `readOnlyRootFilesystem: true`。
- **原生可观测性**：独立监听 `:9090/metrics` 输出 Prometheus 文本格式指标，直接接入集群 Prometheus + Grafana。

如果你想马上试用一下这套方案承载的工具集，可以直接前往 [af 常用工具箱](/tool)。
