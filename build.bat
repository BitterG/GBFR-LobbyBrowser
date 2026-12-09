@echo off
setlocal
cd /d "%~dp0"

if not exist "plugin\xinput9_1_0.dll" (
    echo [build] plugin\xinput9_1_0.dll missing, building companion plugin...
    call "plugin\build_plugin.bat"
    if errorlevel 1 exit /b 1
)

echo [build] building gbfr-lobby-browser.exe (windowsgui, single-exe)...
go build -trimpath -ldflags "-H=windowsgui" -o gbfr-lobby-browser.exe .
if errorlevel 1 (
    echo [build] failed!
    exit /b 1
)
echo [build] built %~dp0gbfr-lobby-browser.exe successfully.
