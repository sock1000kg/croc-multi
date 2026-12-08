@echo off
rem Double-click to open multi-ui. Builds croc from this checkout, then opens the browser.
setlocal
chcp 65001 >nul
cd /d "%~dp0..\.."
where go >nul 2>nul
if %errorlevel%==0 (
  go build -o bin\multi-ui\multi-ui.exe .\tools\multi-ui || goto fail
)
if not exist bin\multi-ui\multi-ui.exe (
  echo Can cai Go truoc: https://go.dev/dl/  roi chay lai file nay.
  goto fail
)
bin\multi-ui\multi-ui.exe %*
if errorlevel 1 goto fail
exit /b 0
:fail
pause
exit /b 1
