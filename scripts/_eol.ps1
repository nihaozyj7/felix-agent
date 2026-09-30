# 临时工具:批量把文件换行符统一为 LF 或 CRLF(便于 edit 工具做多行匹配)
# 用法: powershell -NoProfile -File scripts\_eol.ps1 -Mode lf -Paths "a.vue,b.vue"
param(
  [string]$Mode = 'lf',
  [string]$Paths = ''
)

$list = $Paths -split ','
foreach ($p in $list) {
  $p = $p.Trim()
  if ($p -eq '') { continue }
  $full = Join-Path (Get-Location) $p
  if (-not (Test-Path $full)) { Write-Output "MISS $p"; continue }
  $t = [IO.File]::ReadAllText($full)
  $t = $t -replace "`r`n", "`n"
  if ($Mode -eq 'crlf') { $t = $t -replace "`n", "`r`n" }
  [IO.File]::WriteAllText($full, $t)
  Write-Output "OK $p -> $Mode"
}
