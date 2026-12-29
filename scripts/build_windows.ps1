param(
    [ValidateSet("arm64", "amd64")]
    [string]$Arch = "arm64"
)

$ErrorActionPreference = "Stop"
$ProjectRoot = Split-Path -Parent $PSScriptRoot
Set-Location $ProjectRoot

New-Item -ItemType Directory -Force -Path "dist" | Out-Null

Write-Host "==> Biên dịch Go binary 'bootstrap' cho Linux ($Arch, CGO_ENABLED=0, lambda.norpc)..." -ForegroundColor Cyan
$env:CGO_ENABLED = "0"
$env:GOOS = "linux"
$env:GOARCH = $Arch

go build -trimpath -tags lambda.norpc -ldflags="-s -w" -o "dist/bootstrap" ./cmd/ocr-lambda
if ($LASTEXITCODE -ne 0) { throw "Build bootstrap thất bại" }

# Khôi phục biến môi trường để chạy packzip trên Windows
Remove-Item Env:GOOS -ErrorAction SilentlyContinue
Remove-Item Env:GOARCH -ErrorAction SilentlyContinue

go run ./scripts/packzip.go -bin "dist/bootstrap" -out "dist/function.zip"
if ($LASTEXITCODE -ne 0) { throw "Đóng gói function.zip thất bại" }
