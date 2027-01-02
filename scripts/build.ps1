# 在应用目录构建，保留仓库根的交付和 E2E 路径。
param([Alias('o')][ValidateSet('felix.exe', 'felix-verify')][string]$OutputName = 'felix.exe')
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot

# 仅管理交付目录内已知命名的 Felix 回退文件，不碰测试产物、链接或其他程序。
function Remove-OldBackups([string]$Dir) {
  $pattern = '^felix(?:-(?:prev|old|running)-[0-9]{4,14}\.exe|-[0-9]{6}\.old\.exe|\.running-old\.exe|\.exe\.prev-[0-9]{14})$'
  $backups = @(Get-ChildItem -LiteralPath $Dir -File | Where-Object {
    $_.Name -match $pattern -and !($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -and
      $_.VersionInfo.ProductName -eq 'Felix'
  } | Sort-Object LastWriteTimeUtc -Descending)
  $running = @(Get-Process -Name 'felix*' -ErrorAction SilentlyContinue | ForEach-Object { $_.Path })
  $bytes = 0
  foreach ($file in ($backups | Select-Object -Skip 2)) {
    if ($file.FullName -in $running) { continue }
    try {
      Remove-Item -LiteralPath $file.FullName -ErrorAction Stop
      $bytes += $file.Length
    } catch { Write-Warning "跳过无法清理的旧产物: $($file.Name)" }
  }
  if ($bytes) { Write-Host ('已清理历史产物: {0:N2} MiB' -f ($bytes / 1MB)) }
}
Push-Location (Join-Path $root 'app')
try {
  $env:CGO_ENABLED = '1'
  & wails build -o $OutputName
  if ($LASTEXITCODE -ne 0) { throw 'Wails 构建失败' }
  $dest = Join-Path $root 'build/bin'
  New-Item -ItemType Directory -Force $dest | Out-Null
  $target = Join-Path $dest $OutputName
  if ($OutputName -eq 'felix.exe' -and (Test-Path -LiteralPath $target -PathType Leaf)) {
    # 在同一目录原子替换，复制失败时不破坏上一版。
    $temp = Join-Path $dest ([IO.Path]::GetRandomFileName())
    $backup = Join-Path $dest "felix-prev-$(Get-Date -Format yyyyMMddHHmmss).exe"
    if (Test-Path -LiteralPath $backup) { throw "回退文件已存在: $backup" }
    try {
      Copy-Item "build/bin/$OutputName" $temp
      [IO.File]::Replace($temp, $target, $backup)
    } finally { Remove-Item -LiteralPath $temp -ErrorAction SilentlyContinue }
  } else {
    Copy-Item "build/bin/$OutputName" $dest -Force
  }
  if ($OutputName -eq 'felix.exe') {
    try { Remove-OldBackups $dest } catch { Write-Warning "跳过历史产物清理: $_" }
  }
  Write-Host "交付产物: $dest/$OutputName"
} finally { Pop-Location }
