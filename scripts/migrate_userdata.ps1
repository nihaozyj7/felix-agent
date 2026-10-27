#requires -Version 5
<#
迁移旧的 WebView2 localStorage 数据:Bee(%AppData%\bee.exe) -> Felix(%AppData%\felix.exe)
改名后新 exe 会使用自己的 WebView2 用户数据目录,导致侧边栏对话列表(localStorage 索引
`wrc-chat-index-v1`)看起来是空的;对话正文快照(%AppData%\Felix\conversations)本身一直都在。

本脚本会:结束正在运行的 felix.exe -> 备份现有 WebView2 目录 -> 用 bee.exe 的
Local Storage 覆盖 -> 重新启动应用。脚本可重复执行,但只会生效一次(来源固定)。

用法:双击 migrate_userdata.cmd,或在本目录执行
  powershell -NoProfile -ExecutionPolicy Bypass -File migrate_userdata.ps1
#>

$ErrorActionPreference = 'Stop'

$roaming = $env:APPDATA
$oldRoot = Join-Path $roaming 'bee.exe'
$newRoot = Join-Path $roaming 'felix.exe'
$rel = 'EBWebView\Default\Local Storage'
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$bak = Join-Path $roaming ("felix.exe.bak-" + $stamp)

Write-Host '== Felix 对话数据迁移 ==' -ForegroundColor Cyan

$src = Join-Path $oldRoot $rel
if (-not (Test-Path $src)) {
  Write-Host ("未找到旧的 localStorage 目录: " + $src) -ForegroundColor Red
  Write-Host '无需迁移(可能之前已经迁移过),直接退出。'
  exit 1
}

# 1) 结束正在运行的应用(否则数据库文件被占用)
$procs = Get-Process -Name 'felix' -ErrorAction SilentlyContinue
if ($procs) {
  Write-Host ("正在结束 felix.exe (" + $procs.Count + " 个进程) ...")
  $procs | Stop-Process -Force
  Start-Sleep -Seconds 2
}

# 2) 备份现有的 WebView2 用户数据目录
if (Test-Path $newRoot) {
  Write-Host ("备份现有数据目录 -> " + $bak)
  Copy-Item $newRoot $bak -Recurse -Force
}

# 3) 用旧目录的 Local Storage 覆盖(先移走新的,保留为 .old-<时间>)
$dst = Join-Path $newRoot $rel
New-Item -ItemType Directory -Force -Path (Split-Path $dst) | Out-Null
if (Test-Path $dst) {
  Move-Item $dst ($dst + '.old-' + $stamp) -Force
}
Copy-Item $src $dst -Recurse -Force
Write-Host ("已迁移 localStorage: " + $src + "  ->  " + $dst) -ForegroundColor Green

# 4) 顺带兜底:工作区索引里若还有指向旧目录的路径,改指新目录
$wsIndex = Join-Path $roaming 'Felix\workspace\index.json'
if (Test-Path $wsIndex) {
  $enc = New-Object System.Text.UTF8Encoding($false)
  $txt = [System.IO.File]::ReadAllText($wsIndex)
  $fixed = $txt.Replace('Roaming\\bee\\workspace', 'Roaming\\Felix\\workspace')
  if ($fixed -ne $txt) {
    Copy-Item $wsIndex ($wsIndex + '.bak') -Force
    [System.IO.File]::WriteAllText($wsIndex, $fixed, $enc)
    Write-Host '已修正 workspace/index.json 中指向旧目录的路径。'
  }
}

# 5) 重新启动应用
$exe = Join-Path $PSScriptRoot '..\build\bin\felix.exe'
if (Test-Path $exe) {
  Write-Host ('启动 ' + $exe)
  Start-Process -FilePath (Resolve-Path $exe).Path
} else {
  Write-Host ('未找到 ' + $exe + ',请手动启动应用。') -ForegroundColor Yellow
}

Write-Host ''
Write-Host ('完成。原数据备份: ' + $bak) -ForegroundColor Cyan
Start-Sleep -Seconds 3
