---
title: 分布式游戏后端复盘：从匹配、长连接推送到权威对局服
slug: distributed-game-arch
date: 2026-12-20
summary: 总结游戏平台模块的核心服务边界：物理隔离双 Redis、Open Match 思路的 Director 选主拼局，以及 StatefulSet 承载桌面 UDP 与网页 WebSocket 同房互通。
tags: Go, 分布式系统, 游戏服务端
pinned: false
---

点击首页的 [云原生游戏中心](/games) 可以直接体验这套后端驱动的合作射击游戏。这里记下几个在实战中最有收获的架构取舍。

## 1. 控制面与数据面物理隔离

- **账号与会话**（`account`）走 MySQL 8 + Redis `:6379`；
- **组队、匹配池与对局服心跳**（`matchmaker-api` / `matchmaker-director` / `udp-server`）独享 Redis `:6380`；
- **长连接推送**（`notify`）独立拆服，确保大厅业务发版不会踢掉全服在线玩家的 WebSocket 连接。

## 2. 桌面 UDP 与网页 WebSocket 同房互通

标准 Kubernetes Ingress 只处理七层 HTTP/HTTPS/WS 流量，因此：

- **网页端（WebAssembly）** 走 Ingress 下的 `/gs/udp-server-N`（HTTPS + WebSocket 桥接）；
- **桌面端（Godot）** 直接通过专属 UDP NodePort（`30900`、`30901`...）直连目标对局 Pod 的 `:9000/udp`；
- 两条链路在同一个 `udp-server` 进程内汇聚到同一个 **30Hz 权威房间循环**，实现跨端联机。

## 3. GitOps 驱动的自动发版

所有微服务都走统一的 CI/CD 流水线：PR 阶段校验 `gofmt`、`go vet`、`go test -race` 和镜像构建，合并 `main` 后推私有 Registry 并自动回写部署清单，集群内 Argo CD 自动同步，彻底告别手工 `kubectl apply`。
