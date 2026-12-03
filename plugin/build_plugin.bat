@echo off
setlocal
cd /d "%~dp0"
g++ -O2 -Wall -Wextra -shared -static-libgcc -static-libstdc++ -o xinput9_1_0.dll gbfr_join_bridge.cpp xinput9_1_0.def -lws2_32
if %ERRORLEVEL% neq 0 (
    echo Build failed!
    exit /b %ERRORLEVEL%
)
copy /y xinput9_1_0.dll gbfr_join_bridge.dll >nul
echo Built %~dp0xinput9_1_0.dll and gbfr_join_bridge.dll successfully.
