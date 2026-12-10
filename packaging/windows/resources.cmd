@echo off
rem Builds cmd\tabletdeck-admin\rsrc_windows_amd64.syso (icon, manifest, version) with the
rem Visual Studio Build Tools' resource compiler. Optional: without it the app has no icon.
rem   packaging\windows\resources.cmd [version, e.g. 2026.12.1]
setlocal
set "VSWHERE=%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe"
for /f "usebackq tokens=*" %%i in (`"%VSWHERE%" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do set "VS=%%i"
if not defined VS (
  echo Visual Studio C++ build tools not found. Install "Desktop development with C++" from the Build Tools.
  exit /b 1
)
call "%VS%\VC\Auxiliary\Build\vcvars64.bat" >nul || exit /b 1
cd /d "%~dp0"
set "V=%~1"
rem the numeric part for the version fields: 2026.12.1-test -> 2026,12,1
for /f "tokens=1 delims=-" %%v in ("%V%") do set "N=%%v"
if "%V%"=="" (
  rc /nologo /fo TabletDeck.res TabletDeck.rc || exit /b 1
) else (
  for /f "tokens=1-3 delims=." %%a in ("%N%") do rc /nologo /dVER_NUM=%%a,%%b,%%c,0 /dVER_STR=\"%V%\" /fo TabletDeck.res TabletDeck.rc || exit /b 1
)
cvtres /nologo /machine:x64 /out:..\..\cmd\tabletdeck-admin\rsrc_windows_amd64.syso TabletDeck.res || exit /b 1
rem Go's linker refuses cvtres's absolute "@comp.id" symbol but skips "@feat.00" (same length),
rem so rename it. The symbol only records which compiler made the file.
powershell -NoProfile -Command "$p='..\..\cmd\tabletdeck-admin\rsrc_windows_amd64.syso'; $b=[IO.File]::ReadAllBytes($p); $s=[Text.Encoding]::ASCII.GetString($b); $i=$s.IndexOf('@comp.id'); if ($i -ge 0) { [Text.Encoding]::ASCII.GetBytes('@feat.00').CopyTo($b,$i); [IO.File]::WriteAllBytes($p,$b) }" || exit /b 1
del TabletDeck.res
echo Built cmd\tabletdeck-admin\rsrc_windows_amd64.syso
