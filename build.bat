@echo off
setlocal
cd /d "%~dp0"
go run scripts/build.go %*
exit /b %errorlevel%
