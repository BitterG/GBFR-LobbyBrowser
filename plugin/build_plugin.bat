@echo off
setlocal
cd /d "%~dp0"
g++ -O2 -Wall -Wextra -shared -static-libgcc -static-libstdc++ -o gbfr_join_bridge.dll gbfr_join_bridge.cpp -lws2_32
if %ERRORLEVEL% neq 0 (
    echo Build failed!
    exit /b %ERRORLEVEL%
)
echo Built %~dp0gbfr_join_bridge.dll successfully.
