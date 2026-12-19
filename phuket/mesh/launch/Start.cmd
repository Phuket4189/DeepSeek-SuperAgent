@echo off
setlocal
cd /d "%~dp0" || exit /b 1
set "PHUKET_MESH_HOME=%~dp0profile"
if not exist "%PHUKET_MESH_HOME%\membership.json" (
  echo Device pairing is required before opening this trial.
  pause
  exit /b 1
)
"%~dp0phuket-mesh.exe" open >nul 2>&1
if not errorlevel 1 exit /b 0
echo Phuket Agent - Keep this window open while collaborating.
echo Press Ctrl+C to stop this trial. No system service is installed.
"%~dp0phuket-mesh.exe" serve --open --port 17738
if errorlevel 1 pause
