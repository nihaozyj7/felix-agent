$path = 'C:\Users\Easecat\AppData\Roaming\Felix\logs\ctx-2026-11-06.jsonl'
$l = Get-Content $path -Encoding UTF8
Write-Output ('lines=' + $l.Count)
Write-Output '--- last line ---'
Write-Output $l[-1]
Write-Output '--- kind counts ---'
$l | ForEach-Object { if ($_ -match '"kind":"([^"]+)"') { $matches[1] } } | Group-Object | Sort-Object Count -Descending | Format-Table Count,Name -AutoSize
Write-Output '--- conv counts ---'
$l | ForEach-Object { if ($_ -match '"conv":"([^"]+)"') { $matches[1] } } | Group-Object | Sort-Object Count -Descending | Format-Table Count,Name -AutoSize
Write-Output '--- err by kind/tool ---'
$l | Where-Object { $_ -match '"isErr":true' } | ForEach-Object { if ($_ -match '"tool":"([^"]+)"') { 'tool:' + $matches[1] } else { 'nontool' } } | Group-Object | Format-Table Count,Name -AutoSize
