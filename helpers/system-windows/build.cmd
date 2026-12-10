@echo off
rem Builds tabletdeck-system.exe with the Visual Studio (Build Tools) C++ compiler, x64.
rem Run from any prompt: it finds Visual Studio with vswhere and sets up the compiler itself.
setlocal
set "VSWHERE=%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe"
for /f "usebackq tokens=*" %%i in (`"%VSWHERE%" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do set "VS=%%i"
if not defined VS (
  echo Visual Studio C++ build tools not found. Install "Desktop development with C++" from the Build Tools.
  exit /b 1
)
call "%VS%\VC\Auxiliary\Build\vcvars64.bat" >nul || exit /b 1
cd /d "%~dp0"
cl /nologo /std:c++17 /await /bigobj /O2 /EHsc /W3 /DUNICODE /D_UNICODE main.cpp /Fe:tabletdeck-system.exe /link /SUBSYSTEM:CONSOLE || exit /b 1
del main.obj 2>nul
echo Built %~dp0tabletdeck-system.exe
