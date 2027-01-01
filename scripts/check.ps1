# Felix 交付前门禁:格式 + 静态检查 + 测试 + 前端类型检查
#
#   pwsh scripts/check.ps1              # 全跑
#   pwsh scripts/check.ps1 -SkipTests   # 只跑格式/静态检查/前端构建(改提示词或前端时够用)
#
# 两个坑写在这里,免得下次再踩:
#   1) 裸 `gofmt -l .` 在这个仓库里不可用:工作区的 .go 文件 CRLF/LF 混存(git 索引里是 LF),
#      gofmt 会把所有 CRLF 文件都报成「不合规」(330+ 条假阳性)。下面按 LF 归一化后逐文件比对。
#   2) PowerShell 会给不带引号的 `-flag=值` 在「= 后那个点」拆参:`-coverpkg=./...` 变成
#      `-coverpkg=` + `./...`,Go 收到空 pattern —— 退出码 0、覆盖率照打、profile 不落盘。
#      所有带点号的 go 参数一律加引号。

param([switch]$SkipTests)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent (Split-Path -Parent $PSCommandPath)
$root = Join-Path $root 'app'
Set-Location $root
$fail = 0

Write-Host '== gofmt(按 LF 归一化比对,避开 CRLF 假阳性) =='
$bad = @()
$files = Get-ChildItem -Recurse -Filter *.go -File |
  Where-Object { $_.FullName -notmatch '\\dist\\|\\\.git\\|\\node_modules\\' }
foreach ($f in $files) {
  $text = [Text.Encoding]::UTF8.GetString([IO.File]::ReadAllBytes($f.FullName)) -replace "`r`n", "`n"
  $tmp = Join-Path $env:TEMP ("gofmt-" + [Guid]::NewGuid().ToString("N") + ".go")
  [IO.File]::WriteAllText($tmp, $text, (New-Object Text.UTF8Encoding($false)))
  $out = (& gofmt $tmp 2>$null) -join "`n"
  $code = $LASTEXITCODE
  Remove-Item $tmp -Force
  if ($code -ne 0) { $bad += "$($f.FullName.Replace($root + '\', ''))(解析失败)"; continue }
  if ($out.TrimEnd("`n") -ne $text.TrimEnd("`n")) { $bad += $f.FullName.Replace($root + '\', '') }
}
if ($bad.Count -gt 0) {
  Write-Host "不合规 $($bad.Count) 个(gofmt -w 或按同样方式修):" -ForegroundColor Yellow
  $bad | ForEach-Object { Write-Host "  $_" }
  $fail = 1
} else {
  Write-Host 'gofmt 通过'
}

Write-Host '== 图标(防 appicon 被 Wails 模板默认图顶替) =='
# wails build 在 build/appicon.png 缺失时会悄悄把模板自带的默认图(白底 W)写回工程;
# 平时看不出,等哪天 icon.ico 缺失被重新生成,图标就变成那枚糊的 W。这里提前拦。
$wailsDefaultAppicon = '28332a3b130d1970d208e40b7ab2c84f9ead10199f8c058e08e07fe21fe7ea49'
$appicon = Join-Path $root 'build/appicon.png'
if (-not (Test-Path $appicon)) {
  Write-Host '  build/appicon.png 不存在(换 logo 后请补源图并跑 python scripts/make-icon.py)' -ForegroundColor Yellow
  $fail = 1
} elseif ((Get-FileHash $appicon -Algorithm SHA256).Hash.ToLower() -eq $wailsDefaultAppicon) {
  Write-Host '  build/appicon.png 是 Wails 模板默认图(W 徽标):多半是文件缺失时被 wails build 写回,真 logo 被顶掉了;换回源图后跑 python scripts/make-icon.py' -ForegroundColor Yellow
  $fail = 1
} else {
  Write-Host 'appicon 不是 Wails 模板默认图'
}

Write-Host '== MinGW 全局默认清单(防 .rsrc 被别的工程污染) =='
# 文本编辑器工程曾把 MinGW 的 default-manifest.o 换成自己的 editor.rc(记事本图标 + 30 个文件类型图标);
# GCC specs 每次外部链接都会带上它,ld 合并 .rsrc 失败后把本工程的 icon.ico / 清单整块丢掉,exe 图标就变成别的图。
$gcc = Get-Command gcc -ErrorAction SilentlyContinue
$manifestObj = if ($gcc) { Join-Path (Split-Path -Parent (Split-Path -Parent $gcc.Source)) 'x86_64-w64-mingw32\lib\default-manifest.o' } else { '' }
if ($manifestObj -and (Test-Path $manifestObj)) {
  if (((& objdump -h $manifestObj 2>$null) -join "`n") -match '\.rsrc') {
    Write-Host "  $manifestObj 里有 .rsrc(被别的工程顶替过):重做 gcc -c scripts/mingw-empty-default-manifest.c -o $manifestObj" -ForegroundColor Yellow
    $fail = 1
  } else {
    Write-Host 'default-manifest.o 无 .rsrc,正常'
  }
} else {
  Write-Host '未找到 MinGW default-manifest.o,跳过'
}

# main.go 嵌入 frontend/dist,干净检出时必须先生成资源。
Write-Host '== 前端类型检查 + 构建 =='
Push-Location frontend
& npm run build
if ($LASTEXITCODE -ne 0) { throw '前端构建失败,不能使用旧 dist 继续检查' }
Pop-Location

Write-Host '== go vet =='
& go vet ./...
if ($LASTEXITCODE -ne 0) { $fail = 1 }

Write-Host '== golangci-lint =='
if (Get-Command golangci-lint -ErrorAction SilentlyContinue) {
  & golangci-lint run ./...
  if ($LASTEXITCODE -ne 0) { $fail = 1 }
} else {
  if ($env:GITHUB_ACTIONS -eq 'true') { throw 'CI 缺少 golangci-lint' }
  Write-Host '未安装 golangci-lint,跳过(安装:go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)'
}

# 跨语言测试依赖前端源码,不可复用 Go 测试缓存。
Write-Host '== Settings 前后端字段与默认值一致性 =='
$previous = $env:FELIX_CHECK_SETTINGS
try {
  $env:FELIX_CHECK_SETTINGS = '1'
  & go test . '-run' '^TestSettingsFrontendSync$' '-count=1'
  if ($LASTEXITCODE -ne 0) { $fail = 1 }
} finally { $env:FELIX_CHECK_SETTINGS = $previous }

if (-not $SkipTests) {
  Write-Host '== 前端业务回归 =='
  $tests = @(Get-ChildItem $PSScriptRoot -Filter '*.test.mjs' -File | ForEach-Object FullName)
  & node --test @tests
  if ($LASTEXITCODE -ne 0) { $fail = 1 }

  Write-Host '== go test(含覆盖率聚合) =='
  & go test ./... "-coverpkg=./..." "-timeout" "900s"
  if ($LASTEXITCODE -ne 0) { $fail = 1 }
}

if ($fail -ne 0) {
  Write-Host '门禁未通过' -ForegroundColor Red
  exit 1
}
Write-Host '门禁通过' -ForegroundColor Green
