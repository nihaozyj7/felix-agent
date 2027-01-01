# 在应用目录构建，保留仓库根的交付和 E2E 路径。
param([Alias('o')][ValidateSet('felix.exe', 'felix-verify')][string]$OutputName = 'felix.exe')
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location (Join-Path $root 'app')
try {
  $env:CGO_ENABLED = '1'
  & wails build -o $OutputName
  if ($LASTEXITCODE -ne 0) { throw 'Wails 构建失败' }
  $dest = Join-Path $root 'build/bin'
  New-Item -ItemType Directory -Force $dest | Out-Null
  Copy-Item "build/bin/$OutputName" $dest -Force
  Write-Host "交付产物: $dest/$OutputName"
} finally { Pop-Location }
