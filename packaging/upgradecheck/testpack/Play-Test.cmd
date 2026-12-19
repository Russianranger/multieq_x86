@echo off
setlocal
cd /d "%~dp0" || exit /b 1
if not exist ".\RoF2\eqgame.exe" (
    echo Put a separate copy of your Rain of Fear 2 client in the RoF2 folder here.
    echo The launcher will modify that copy. See START-HERE.txt for details.
    if /i not "%~1"=="--ci" pause
    exit /b 3
)
echo Close your regular MultiEQ server first. This uses TestWorld and the RoF2 copy.
echo Keep this window open while playing. Log out before pressing Ctrl+C here.
".\multieqctl.exe" -data "%CD%\TestWorld" -pack-dir "%CD%" -client "%CD%\RoF2" launch
set "result=%errorlevel%"
if not "%result%"=="0" echo The test could not start. Keep the console message and TestWorld\logs.
if /i not "%~1"=="--ci" pause
exit /b %result%
