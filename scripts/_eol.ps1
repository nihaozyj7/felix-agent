param(
  [Parameter(Mandatory = $true)][string]$Mode,
  [Parameter(Mandatory = $true)][string]$Paths
)
# 纯 ASCII 脚本:PowerShell 5.1 会把无 BOM 的 UTF-8 按 ANSI 读,中文注释会吞掉后续赋值行。
$lfChar = [char]10
$lf = [string]$lfChar
$crlf = [string]$lfChar + $lf
foreach ($f in ($Paths -split ',')) {
  $p = $f.Trim()
  if ($p -eq '') { continue }
  $t = [System.IO.File]::ReadAllText($p)
  if ($Mode -eq 'lf') {
    $n = $t.Replace($crlf, $lf)
  } else {
    $t = $t.Replace($crlf, $lf)
    $n = $t.Replace($lf, $crlf)
  }
  [System.IO.File]::WriteAllText($p, $n)
  Write-Output ("ok " + $p)
}
