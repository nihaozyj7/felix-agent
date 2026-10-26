param([string]$Path, [string]$Eol = 'lf')
$full = (Resolve-Path $Path).Path
$t = [IO.File]::ReadAllText($full)
$t = $t -replace "`r`n", "`n"
if ($Eol -eq 'crlf') { $t = $t -replace "`n", "`r`n" }
[IO.File]::WriteAllText($full, $t)
Write-Output ("converted " + $Path + " -> " + $Eol)
