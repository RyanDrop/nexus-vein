@echo off
setlocal
pushd "%~dp0"
if errorlevel 1 exit /b 1
".\NexusVein.exe" ui --snapshot "nexusvein.json"
set "nexusExit=%errorlevel%"
popd
if not "%nexusExit%"=="0" pause
exit /b %nexusExit%
