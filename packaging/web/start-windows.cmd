@echo off
setlocal
cd /d "%~dp0"
iot-device-simulator.exe -config config.example.json
