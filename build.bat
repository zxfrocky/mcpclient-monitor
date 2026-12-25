@echo off
rem Build mcpclient-monitor with the embedded frontend.
rem `mygo build` runs buildCommand (npm run build:web) and embeds frontendDist
rem (dist/) into the exe, outputting to build/. A plain `go build` produces the
rem "No frontend" error when the exe is run.
setlocal
cd /d "%~dp0"

call node_modules\.bin\mygo.cmd build
if errorlevel 1 (
    echo.
    echo [build.bat] mygo build failed.
    exit /b 1
)

rem Copy the built app exe (not the *-setup installer) to the project root
rem so double-clicking it works. `mygo build` writes to build\<platform>-<arch>\
rem (e.g. build\windows-amd64\).
set "COPIED="
for /d %%d in ("build\*") do (
    for %%f in ("%%d\*.exe") do (
        echo %%~nf | findstr /i "setup" >nul || (
            copy /y "%%~ff" "mcpclient-monitor.exe" >nul
            set "COPIED=1"
        )
    )
)
if not defined COPIED (
    echo.
    echo [build.bat] No exe found in build\ - nothing copied.
    exit /b 1
)

echo.
echo [build.bat] Done: mcpclient-monitor.exe (frontend embedded)
