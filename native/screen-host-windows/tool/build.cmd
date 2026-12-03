@echo off
rem Configure, build and test with the newest Visual Studio C++ tools (vswhere).
setlocal
set VSLANG=1033
for /f "usebackq delims=" %%i in (`"%ProgramFiles(x86)%\Microsoft Visual Studio\Installer\vswhere.exe" -latest -products * -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath`) do set VSROOT=%%i
if not defined VSROOT (echo no Visual Studio C++ tools found & exit /b 1)
call "%VSROOT%\VC\Auxiliary\Build\vcvars64.bat" >nul || exit /b 1
set CONFIG=%1
if "%CONFIG%"=="" set CONFIG=Release
cmake -S . -B build -G Ninja -DCMAKE_BUILD_TYPE=%CONFIG% >build-configure.log 2>&1 || (type build-configure.log & exit /b 1)
cmake --build build || exit /b 1
ctest --test-dir build --output-on-failure || exit /b 1
