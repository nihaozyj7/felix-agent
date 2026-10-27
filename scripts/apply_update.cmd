@echo off
rem ============================================================
rem Apply the new build (felix-new.exe) as felix.exe and restart.
rem
rem Why same exe name matters: WebView2 stores localStorage under
rem   %AppData%\[exe name]\EBWebView
rem The one-time migration of old UI state (chat index, preferences)
rem reads that folder. If you run felix-new.exe directly, it uses a
rem brand-new (empty) WebView2 folder and the old chat list will not
rem be migrated. So: close felix.exe, overwrite it, then start again.
rem ============================================================
chcp 65001 >nul
cd /d "%~dp0..\build\bin"
if not exist "felix-new.exe" (
  echo [ERROR] felix-new.exe not found in %CD%
  pause
  exit /b 1
)
echo Closing felix.exe ...
taskkill /IM felix.exe /F >nul 2>&1
timeout /t 2 /nobreak >nul
echo Replacing felix.exe ...
copy /Y "felix-new.exe" "felix.exe" >nul
if errorlevel 1 (
  echo [ERROR] copy failed: felix.exe is still locked. Close it and retry.
  pause
  exit /b 1
)
echo Starting felix.exe ...
start "" "felix.exe"
echo Done. Old UI state will be migrated to %%AppData%%\Felix\uistate on startup.
pause
