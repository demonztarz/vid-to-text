@echo off
rem Drag a video file onto this file to process it.
if "%~1"=="" (
  echo Drag a video file onto this file, or run: vid2text run video.mp4
  pause
  exit /b 1
)
cd /d "%~dp1"
"%~dp0vid2text.exe" run "%~1" -small -best
pause
