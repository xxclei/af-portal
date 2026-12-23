---
title: 用 5 台机器搭起个人云原生门户：三 Namespace 隔离实践
slug: welcome-k8s-homelab
date: 2026-12-23
summary: 记录如何在一个 5 节点 Kubernetes 集群上，通过 ingress-nginx 与 Argo CD GitOps，把个人博客（home）、常用工具箱（tool）与分布式游戏平台（game）清晰隔离开来。
tags: Kubernetes, GitOps, 架构设计
pinned: true
---

欢迎来到 **af 的个人空间**。这个站点本身就是运行在自建 5 节点 Kubernetes 集群上的真实线上实验场。

## 为什么要拆成三个 Namespace？

在同一个公网入口（`ingress-nginx`）背后，把不同生命周期和不同安全边界的应用放到独立的 Namespace，是性价比最高的治理方式：

| Namespace | 职责 | 公网路径 | 代码仓库 |
| --- | --- | --- | --- |
| `home` | 个人博客与总门户首页 | `/` | `xxclei/af-portal` |
| `tool` | 开发者与日常常用工具箱 | `/tool` | `xxclei/af-portal` |
| `game` | 分布式联机游戏后端与门户 | `/games` `/play` `/login` | `xxclei/distributed-game-server` |

## 统一入口如何路由？

`ingress-nginx` 会自动收集集群里**所有 Namespace** 下的 Ingress 规则并合并到同一份转发配置中，按“最长路径前缀优先”匹配：

```text
用户请求
  ├─ /          ──▶ home/home:80     （个人博客首页）
  ├─ /tool/...  ──▶ tool/tool:80     （常用工具箱）
  └─ /games/... ──▶ game/web:80      （云原生游戏中心）
```

> 未来如果为集群绑定域名，只需要在对应 Ingress 中加上 `host` 字段，即可无缝从路径隔离升级为子域名隔离。

## 如何持续写新文章？

本博客采用 **Go 无状态服务 + `embed.FS` 内嵌 Markdown**，不依赖任何数据库：

1. 在 `internal/home/content/posts/` 下新增一个 `.md` 文件；
2. 提交 PR，GitHub Actions 自动跑测试、编译 `FROM scratch` 最小镜像并推至私有 Registry；
3. 自动回写 `deploy/k8s/home/deployment.yaml`，Argo CD 秒级滚动发布，零停机上线。
