@echo off
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0ic7610.ps1" status
echo.
pause
