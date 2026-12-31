# Felix 端到端(E2E)统一入口:按分组 / 按名字挑脚本跑,或只列出。-List 不动任何东西
#
#   pwsh scripts/e2e.ps1 -List                        # 只列出(不跑)
#   pwsh scripts/e2e.ps1 -List -Group probe           # 只列某一组
#   pwsh scripts/e2e.ps1 compact                      # 名字前缀:命中 compact 那 4 个,按清单顺序跑
#   pwsh scripts/e2e.ps1 -Name sidebar-elapsed,plan-panel   # 精确名(可多个,逗号分隔)
#   pwsh scripts/e2e.ps1 -Group verify -Name 'sidebar-*'    # 组内筛选 + 通配
#   pwsh scripts/e2e.ps1 -Group probe
#   pwsh scripts/e2e.ps1 nav-rail -ScriptArgs 40,fit  # 位置参数透传给脚本(只能给单个脚本)
#   pwsh scripts/e2e.ps1 guidance -ScriptArgs '--complete'
#   pwsh scripts/e2e.ps1 -Group verify -KeepGoing     # 有脚本失败也继续跑完其余
#
# 为什么要有这个入口:脚本有 35 个,各自对产物/依赖的要求不一样(有的只认 felix-verify.exe,
# 有的只认 build/bin/felix.exe,有的根本不要 exe 而是起 vite dev server 渲染探针页),
# 位置参数也只有 nav-rail(N / fit)和 guidance(--complete)两处。以前每次都得翻脚本头注释猜。
# 这里把「哪个脚本要什么」收成一张表,跑之前先自检,缺东西的脚本直接跳过并说清补法,
# 而不是等它跑到一半抛 ENOENT。
#
# 三条硬约束(别改掉):
#   1) 一律串行跑:它们共用 build/bin 里的产物名、7200 段固定端口与唯一的 WebView2 前台窗口,
#      并发跑会互相抢产物 / 端口 / 焦点,出来的失败是假的。
#   2) 缺依赖只跳过不代跑修复(不自动 `wails build`、不自动复制 exe):产物过期比缺产物更难查,
#      自己决定要不要复制 build\bin\felix.exe → felix-verify.exe。
#   3) 表里没有的 scripts/e2e-*.mjs 视为「未登记」,按 verify 组兜底并提示补表,不静默漏跑。

param(
  # 脚本名(可多个,逗号分隔)。支持全名 / 省掉 e2e- 前缀 / 省掉 .mjs / 前缀 / 通配,如 sidebar-、sidebar-*
  [Parameter(Position = 0)] [string[]]$Name,
  # 分组:probe(探针页) / verify(界面 E2E) / delivery(交付产物)
  [ValidateSet('probe', 'verify', 'delivery')] [string]$Group,
  # 只列出,不执行
  [switch]$List,
  # 透传给脚本的位置参数(只能选单个脚本时用)
  [string[]]$ScriptArgs,
  # 有脚本失败 / 跳过后继续跑剩下的
  [switch]$KeepGoing
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $PSCommandPath)
Set-Location $root

# 分组说明
$groups = [ordered]@{
  probe    = '探针页(临界组件渲染:vite dev server + playwright,不需要 exe)'
  verify   = '界面 E2E(需要 build/bin/felix-verify.exe;少数几个也认 felix.exe)'
  delivery = '交付产物 E2E(只认 build/bin/felix.exe)'
}
# exe = 这个脚本实际认的产物:
#   verify  只认 build/bin/felix-verify(.exe)      felix  只认 build/bin/felix.exe
#   any     两者任一                                none   不要 exe(探针组)
$catalog = @(
  # ---- probe:探针页(无 exe) ----
  @{ n = 'nav-rail'; g = 'probe'; exe = 'none'; note = '位置参数:N(默认 10)、fit:`... 40` 虚拟滚动、`... 4 fit` 不足一屏' }
  @{ n = 'smooth-scroll'; g = 'probe'; exe = 'none'; note = '探针页 scrollprobe.html' }
  @{ n = 'statusbar-align'; g = 'probe'; exe = 'none'; note = '探针页 sbalign.html' }
  @{ n = 'virtual-window'; g = 'probe'; exe = 'none'; note = '探针页 navprobe.html?n=40&tall=1' }

  # ---- verify:界面 E2E ----
  @{ n = 'ask-other'; g = 'verify'; exe = 'any'; note = '按 mtime 取最新产物(felix.exe → felix-verify(.exe))' }
  @{ n = 'blank-think'; g = 'verify'; exe = 'any'; note = '按 mtime 取 build/bin 下最新 felix*.exe' }
  @{ n = 'bubble-local-image'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'builtin-draw'; g = 'verify'; exe = 'verify'; note = '脚本头写的 copy felix.exe felix-verify.exe 即为此处的 exe 限制' }
  @{ n = 'collab-panel'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'collab-wait'; g = 'verify'; exe = 'any'; note = '优先 felix-verify.exe,没有就用 felix.exe(复制成带 pid 的临时 exe)' }
  @{ n = 'compact-card'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'compact-history'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'compact-panel'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'compact-progress'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'context-tabs-head'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'conv-rate-isolation'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'new-conv-workspace'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'newchat-pending'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'overlay-dismiss'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'picker-default'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'plan-panel'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'promote-conv'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'reply-rate'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'round-think-preview'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'sidebar-elapsed'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'sidebar-group-sort-fold'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'sidebar-header-align'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'sidebar-keep-empty-group'; g = 'verify'; exe = 'verify'; note = '重启段会再拉起同一个 exe' }
  @{ n = 'startmode-persist'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'statusbar-collab-usage'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'tool-file-preview'; g = 'verify'; exe = 'verify'; note = '' }
  @{ n = 'workspace-resync'; g = 'verify'; exe = 'verify'; note = '' }

  # ---- delivery:只认 build/bin/felix.exe ----
  @{ n = 'guidance'; g = 'delivery'; exe = 'felix'; note = '默认中途停止;要测自然结束加 -ScriptArgs ''--complete''' }
  @{ n = 'kill-recovery'; g = 'delivery'; exe = 'felix'; note = '中途 taskkill 强杀再重启;可用环境变量 FELIX_E2E_EXE 换产物' }
  @{ n = 'loop'; g = 'delivery'; exe = 'felix'; note = '主任务 + 复核闭环,含强杀重启' }
)

# 未登记的新脚本兜底:按 verify 组、任一产物即可,并在 -List 里点出来
$known = @{}
foreach ($e in $catalog) { $known[($e.n)] = $true }
$files = @(Get-ChildItem (Join-Path $root 'scripts') -Filter 'e2e-*.mjs' -File | Sort-Object Name)
$unknown = @()
foreach ($f in $files) {
  $short = $f.Name -replace '^e2e-', '' -replace '\.mjs$', ''
  if (-not $known.ContainsKey($short)) {
    $unknown += $short
    $catalog += @{ n = $short; g = 'verify'; exe = 'any'; note = '未登记(不在 e2e.ps1 的清单里,按 verify 兜底)' }
  }
}

# ---- 依赖自检(探针组要 vite / playwright / chrome-headless-shell,其余看 exe) ----
$binDir = Join-Path $root 'build\bin'
$verifyExe = @('felix-verify.exe', 'felix-verify') |
  ForEach-Object { Join-Path $binDir $_ } |
  Where-Object { Test-Path $_ } |
  Select-Object -First 1
$felixExe = if ($env:FELIX_E2E_EXE -and (Test-Path $env:FELIX_E2E_EXE)) { $env:FELIX_E2E_EXE } else { Join-Path $binDir 'felix.exe' }
$haveFelix = Test-Path $felixExe

$viteOk = Test-Path (Join-Path $root 'frontend\node_modules\vite\bin\vite.js')
$chromeOk = Test-Path (Join-Path $env:LOCALAPPDATA 'ms-playwright\chromium_headless_shell-1228\chrome-headless-shell-win64\chrome-headless-shell.exe')
# 探针脚本是从 %APPDATA%\Felix\skills\motion-showreel\scripts\package.json 处 createRequire 解 playwright,
# 所以这里按同一起点问 node 能不能解到,别自己猜目录。
$pwScript = "const{createRequire}=require('node:module');const p=require('node:path');const b=p.join(process.env.APPDATA||'','Felix','skills','motion-showreel','scripts','package.json');try{createRequire(b).resolve('playwright');process.exit(0)}catch(e){process.exit(3)}"
& node -e $pwScript 2>$null | Out-Null
$pwOk = ($LASTEXITCODE -eq 0)

# 缺什么就用一个短标签表示(列表里跟在行尾),补法统一放在 $remedies 里列一次——
# 二十几个脚本缺同一个 exe 时,逐行重复一整段「先 wails build」只会把清单淹掉。
$remedies = [ordered]@{
  '缺 felix-verify'     = '缺 build/bin/felix-verify(.exe):先 wails build -o felix-verify(Windows 上产物无扩展名,改名 felix-verify.exe),或 Copy-Item build\bin\felix.exe build\bin\felix-verify.exe'
  '缺 felix.exe'        = '缺 build/bin/felix.exe:先 wails build(只认 felix.exe 的是 delivery 组)'
  '缺产物'              = '缺 build/bin 下的 felix-verify(.exe) 与 felix.exe:先 wails build -o felix-verify 或 wails build'
  '缺 vite'             = '缺 frontend\node_modules\vite:先在 frontend 目录下 npm install'
  '缺 playwright'       = 'playwright 解不到:探针脚本从 $env:APPDATA\Felix\skills\motion-showreel\scripts\package.json 起 createRequire,在那儿装 playwright'
  '缺 chrome-headless'  = '缺 chrome-headless-shell:$env:LOCALAPPDATA\ms-playwright\chromium_headless_shell-1228\chrome-headless-shell-win64\chrome-headless-shell.exe'
}

function Get-MissingTag($entry) {
  switch ($entry.exe) {
    'none' {
      if (-not $viteOk) { return '缺 vite' }
      if (-not $pwOk) { return '缺 playwright' }
      if (-not $chromeOk) { return '缺 chrome-headless' }
      return $null
    }
    'verify' { if (-not $verifyExe) { return '缺 felix-verify' }; return $null }
    'felix' { if (-not $haveFelix) { return '缺 felix.exe' }; return $null }
    'any' { if (-not ($verifyExe -or $haveFelix)) { return '缺产物' }; return $null }
  }
  return $null
}

function ConvertTo-ShortName([string]$token) {
  $t = $token.Trim().Trim('"').Trim("'")
  $t = $t -replace '\\', '/'
  $t = ($t -split '/')[-1]
  $t = $t -replace '\.mjs$', ''
  $t = $t -replace '^e2e-', ''
  return $t.ToLowerInvariant()
}

# 名字 -> 条目:通配 > 精确 > 前缀;还匹配不到就把候选报出来
function Find-Entries($entries, [string]$token) {
  $s = ConvertTo-ShortName $token
  if (-not $s) { return @() }
  if ($s -match '[*?]') { return @($entries | Where-Object { $_.n -like $s }) }
  $exact = @($entries | Where-Object { $_.n -eq $s })
  if ($exact.Count -gt 0) { return $exact }
  return @($entries | Where-Object { $_.n.StartsWith($s) })
}

function Format-ExeTag($exe) {
  switch ($exe) {
    'verify' { return 'felix-verify' }
    'felix' { return 'felix.exe' }
    'any' { return '任意产物' }
    default { return '(无 exe)' }
  }
}

# ---- 选择 ----
$selected = @($catalog)
if ($Group) { $selected = @($selected | Where-Object { $_.g -eq $Group }) }
if ($Name -and @($Name).Count -gt 0) {
  $picked = @()
  foreach ($raw in @($Name)) {
    # `pwsh -File` 会把 `a,b` 当一整个字符串传进来,所以这里再按逗号/空白拆一次;
    # 通配符不在这批字符里,不会被拆坏。
    foreach ($tok in ($raw -split '[,;\s]+')) {
      if (-not $tok -or -not $tok.Trim()) { continue }
      $hit = @(Find-Entries $selected $tok)
      if ($hit.Count -eq 0) {
        Write-Host "没匹配到脚本:$tok" -ForegroundColor Red
        $avail = ($selected | ForEach-Object { $_.n }) -join '、'
        Write-Host "可选($($selected.Count) 个):$avail" -ForegroundColor Yellow
        exit 1
      }
      $picked += $hit
    }
  }
  $want = @{}
  foreach ($p in $picked) { $want[$p.n] = $true }
  $selected = @($selected | Where-Object { $want.ContainsKey($_.n) })
}

if ($selected.Count -eq 0) {
  Write-Host '没有选到任何脚本(检查 -Group / 名字)。用 -List 看清单。' -ForegroundColor Red
  exit 1
}

# ---- 列出模式 ----
if ($List) {
  Write-Host "Felix E2E 清单($($selected.Count) 个;只列出,不执行)" -ForegroundColor Cyan
  foreach ($g in $groups.Keys) {
    $rows = @($selected | Where-Object { $_.g -eq $g })
    if ($rows.Count -eq 0) { continue }
    Write-Host ''
    Write-Host "[$g] $($groups[$g])" -ForegroundColor Cyan
    foreach ($e in $rows) {
      $miss = Get-MissingTag $e
      $line = '  {0,-28} {1,-13} {2}' -f $e.n, (Format-ExeTag $e.exe), $e.note
      if ($miss) {
        Write-Host ($line.TrimEnd() + "  ← $miss") -ForegroundColor DarkYellow
      } else {
        Write-Host $line.TrimEnd()
      }
    }
  }
  # 缺的东西列一次补法,别在每个脚本行上重复二十遍
  $missing = @($selected | ForEach-Object { Get-MissingTag $_ } | Where-Object { $_ } | Select-Object -Unique)
  if ($missing.Count -gt 0) {
    Write-Host ''
    Write-Host '当前环境缺(这些脚本会被跳过):' -ForegroundColor Yellow
    foreach ($m in $missing) { Write-Host "  $m → $($remedies[$m])" }
  }
  if ($unknown.Count -gt 0) {
    Write-Host ''
    Write-Host "未登记到清单里的脚本:$($unknown -join '、')(请补进 scripts/e2e.ps1 的 `$catalog)" -ForegroundColor Yellow
  }
  Write-Host ''
  Write-Host '只列出,未执行。去掉 -List 即按上面顺序串行跑;用法见脚本头注释。' -ForegroundColor DarkGray
  exit 0
}

if ($ScriptArgs -and $selected.Count -gt 1) {
  Write-Host "-ScriptArgs 只能给单个脚本(选中的 $($selected.Count) 个不知道该透传给谁)" -ForegroundColor Red
  exit 1
}

# ---- 执行(串行) ----
$extra = @()
if ($ScriptArgs) { $extra = @($ScriptArgs) }
$results = @()
$failed = 0

foreach ($i in 0..($selected.Count - 1)) {
  $e = $selected[$i]
  $script = Join-Path $root ("scripts/e2e-{0}.mjs" -f $e.n)
  $miss = Get-MissingTag $e
  if ($miss) {
    Write-Host "跳过 e2e-$($e.n):$miss → $($remedies[$miss])" -ForegroundColor Yellow
    $results += [pscustomobject]@{ 脚本 = "e2e-$($e.n)"; 结果 = '跳过'; 耗时 = '' }
    $failed++
    if (-not $KeepGoing) {
      $left = @($selected[($i + 1)..($selected.Count - 1)] | ForEach-Object { $_.n })
      if ($i -lt $selected.Count - 1) { Write-Host "余下 $($selected.Count - 1 - $i) 个未跑(加 -KeepGoing 继续):$($left -join '、')" -ForegroundColor DarkGray }
      break
    }
    continue
  }
  $display = "node scripts/e2e-$($e.n).mjs"
  if ($extra.Count -gt 0) { $display += ' ' + ($extra -join ' ') }
  Write-Host "==> $display" -ForegroundColor Cyan
  $sw = [Diagnostics.Stopwatch]::StartNew()
  & node $script @extra
  $code = $LASTEXITCODE
  $sw.Stop()
  $status = if ($code -eq 0) { '通过' } else { "失败(code=$code)" }
  $color = if ($code -eq 0) { 'Green' } else { 'Red' }
  Write-Host "<== e2e-$($e.n) $status,耗时 $([int]$sw.Elapsed.TotalSeconds)s" -ForegroundColor $color
  $results += [pscustomobject]@{ 脚本 = "e2e-$($e.n)"; 结果 = $status; 耗时 = "$([int]$sw.Elapsed.TotalSeconds)s" }
  if ($code -ne 0) {
    $failed++
    if (-not $KeepGoing) {
      if ($i -lt $selected.Count - 1) {
        $left = @($selected[($i + 1)..($selected.Count - 1)] | ForEach-Object { $_.n })
        Write-Host "余下 $($selected.Count - 1 - $i) 个未跑(加 -KeepGoing 继续):$($left -join '、')" -ForegroundColor DarkGray
      }
      break
    }
  }
}

Write-Host ''
Write-Host '== 汇总 ==' -ForegroundColor Cyan
$results | Format-Table -AutoSize | Out-String | Write-Host
if ($failed -gt 0) {
  Write-Host "有 $failed 个脚本失败 / 被跳过" -ForegroundColor Red
  exit 1
}
Write-Host '全部通过' -ForegroundColor Green
