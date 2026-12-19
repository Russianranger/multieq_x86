@echo off
setlocal
cd /d "%~dp0" || exit /b 1
echo Close your regular MultiEQ server before running this check.
echo This creates or reuses the TestWorld folder beside this file.
echo First setup can take several minutes. The server will stop after its check.
".\multieqctl.exe" -data "%CD%\TestWorld" -pack-dir "%CD%" -no-client -smoke 120s launch
set "result=%errorlevel%"
if not "%result%"=="0" echo The check failed. Keep the console message and TestWorld\logs.
if /i not "%~1"=="--ci" pause
exit /b %result%
