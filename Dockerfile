# syntax=docker/dockerfile:1.7
# 第一阶段：按 SERVICE 参数编译 home / tool / job 无状态 Go Web 服务
FROM golang:1.25-bookworm AS build
ARG SERVICE=home
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/${SERVICE}/ ./cmd/${SERVICE}/
COPY internal/ ./internal/

RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/service ./cmd/${SERVICE}

# 第二阶段：极简 scratch 运行时镜像（非 root 65532，无 Shell 攻击面）
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/service /service
USER 65532:65532

ENV LISTEN_ADDR=:8080
ENV METRICS_ADDR=:9090
EXPOSE 8080 9090
ENTRYPOINT ["/service"]
