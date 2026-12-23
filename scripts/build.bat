@echo off
rem 编译 zedge Go 后端（Windows）：输出 bin\zws-server.exe
setlocal
cd /d "%~dp0\.."
if "%VERSION%"=="" set VERSION=dev
set CGO_ENABLED=0
go build -tags plugaccess -trimpath -ldflags "-s -w -X main.version=%VERSION%" -o bin\zws-server.exe .\cmd\server
if errorlevel 1 exit /b 1
cd frontend
call npm ci
if errorlevel 1 exit /b 1
call npm run build
echo [build] 后端 bin\zws-server.exe + 前端 frontend\dist
