@echo off
cd /d "%~dp0"
Core-X.exe
if errorlevel 1 pause
