<#
.SYNOPSIS
    af-portal 一键构建、推送私有 Registry、回写 GitOps 清单并触发 Argo CD 同步脚本。
.EXAMPLE
    .\scripts\deploy.ps1
    .\scripts\deploy.ps1 -Services home,job
#>
param(
    [string[]]$Services = @("home", "tool", "job"),
    [switch]$SkipTests,
    [switch]$SkipGitPush
)

$ErrorActionPreference = 'Stop'
$repoRoot = Split-Path -Parent $PSScriptRoot
Set-Location $repoRoot

Write-Host "==> [1/5] 检查代码并运行测试..." -ForegroundColor Cyan
if (-not $SkipTests) {
    go vet ./...
    if ($LASTEXITCODE -ne 0) { throw "go vet 失败" }
    go test -count=1 ./...
    if ($LASTEXITCODE -ne 0) { throw "go test 失败" }
}

$sha = (git rev-parse HEAD).Trim()
$shortSha = $sha.Substring(0, 7)
$tmpLocal = Join-Path $env:TEMP ("af_portal_build_" + $shortSha)
if (Test-Path $tmpLocal) { Remove-Item $tmpLocal -Recurse -Force }
New-Item -ItemType Directory -Path $tmpLocal | Out-Null

try {
    Write-Host "==> [2/5] 交叉编译 Linux amd64 静态二进制 ($shortSha)..." -ForegroundColor Cyan
    $env:CGO_ENABLED = "0"
    $env:GOOS = "linux"
    $env:GOARCH = "amd64"
    foreach ($svc in $Services) {
        $outBin = Join-Path $tmpLocal ("service-" + $svc)
        Write-Host "    building ./cmd/$svc -> $outBin"
        go build -trimpath -ldflags="-s -w" -o $outBin ("./cmd/" + $svc)
        if ($LASTEXITCODE -ne 0) { throw "编译 $svc 失败" }
    }
    Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue

    Write-Host "==> [3/5] 上传至 game-storage (10.10.0.13:5000) 打包 FROM scratch 并推送..." -ForegroundColor Cyan
    $remoteDir = "/tmp/af-portal-build-$shortSha"
    ssh -o BatchMode=yes game-storage "rm -rf $remoteDir && mkdir -p $remoteDir"
    if ($LASTEXITCODE -ne 0) { throw "无法连接 game-storage" }

    scp -q -o BatchMode=yes "$tmpLocal\service-*" "game-storage:${remoteDir}/"
    if ($LASTEXITCODE -ne 0) { throw "上传二进制失败" }

    $svcListStr = ($Services -join " ")
    $remoteTemplate = @'
set -euo pipefail
cd "__REMOTE_DIR__"
cp /etc/ssl/certs/ca-certificates.crt ./ca-certificates.crt
for svc in __SVCS__; do
  chmod +x "service-${svc}"
  cat > "Dockerfile.${svc}" <<EOF
FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY service-${svc} /service
USER 65532:65532
ENV LISTEN_ADDR=:8080
ENV METRICS_ADDR=:9090
EXPOSE 8080 9090
ENTRYPOINT ["/service"]
EOF
  docker build -q -f "Dockerfile.${svc}" -t "127.0.0.1:5000/af-${svc}:__SHA__" .
  docker push -q "127.0.0.1:5000/af-${svc}:__SHA__"
  docker rmi -f "127.0.0.1:5000/af-${svc}:__SHA__" >/dev/null 2>&1 || true
  echo "PUSHED af-${svc}:__SHA__"
done
rm -rf "__REMOTE_DIR__"
'@
    $remoteScript = $remoteTemplate.
        Replace("__REMOTE_DIR__", $remoteDir).
        Replace("__SVCS__", $svcListStr).
        Replace("__SHA__", $sha).
        Replace("`r`n", "`n")
    $remoteScript | ssh -o BatchMode=yes game-storage "bash -s"
    if ($LASTEXITCODE -ne 0) { throw "远程构建或推送私有 Registry 失败" }

    Write-Host "==> [4/5] 回写 deploy/k8s/*/deployment.yaml 镜像标签 -> $shortSha..." -ForegroundColor Cyan
    foreach ($svc in $Services) {
        $yamlPath = Join-Path $repoRoot ("deploy\k8s\" + $svc + "\deployment.yaml")
        if (Test-Path $yamlPath) {
            $content = Get-Content $yamlPath -Raw -Encoding UTF8
            $updated = [regex]::Replace($content, "(10\.10\.0\.13:5000/af-${svc}:)[0-9a-f]+", "`${1}$sha")
            [System.IO.File]::WriteAllText($yamlPath, $updated, (New-Object System.Text.UTF8Encoding($false)))
        }
    }

    if (-not $SkipGitPush) {
        Write-Host "==> [5/5] 提交并推送 GitOps 变更，同时触发 Argo CD 同步..." -ForegroundColor Cyan
        git add deploy/k8s/
        git diff --cached --quiet
        if ($LASTEXITCODE -ne 0) {
            git commit -m "chore(gitops): bump af-portal images to $shortSha [skip ci]"
            git push origin main
            if ($LASTEXITCODE -ne 0) { throw "git push 失败" }
        }
        ssh -o BatchMode=yes k8s-a 'for app in home-portal tool-box job-assistant; do kubectl annotate app $app -n argocd argocd.argoproj.io/refresh=hard --overwrite 2>/dev/null || true; done'
    }

    Write-Host ""
    Write-Host "✓ 一键部署完成！镜像标签：$sha" -ForegroundColor Green
    Write-Host "  • 博客首页：http://47.108.56.177/"
    Write-Host "  • 游戏中心：http://47.108.56.177/games"
    Write-Host "  • 工具箱  ：http://47.108.56.177/tool"
    Write-Host "  • 求职助手：http://47.108.56.177/job"
} finally {
    Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
    if (Test-Path $tmpLocal) { Remove-Item $tmpLocal -Recurse -Force -ErrorAction SilentlyContinue }
}
