@echo off
rem Drag a video file onto this file to process it without the app window.
rem (You can also just double-click vid2text.exe to use the app.)
if "%~1"=="" (
  echo Drag a video file onto this file, or double-click vid2text.exe to open the app.
  pause
  exit /b 1
)
cd /d "%~dp1"
"%~dp0vid2text-cli.exe" run "%~1" -small -best
pause
