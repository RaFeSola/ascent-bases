@echo off
chcp 65001 >nul
set DEST=%LOCALAPPDATA%\AscentBases
echo Instalando o Ascent Bases em %DEST% ...
taskkill /im AscentBases.exe /f >nul 2>&1
if not exist "%DEST%" mkdir "%DEST%"
copy /y "%~dp0AscentBases.exe" "%DEST%\" >nul
if exist "%DEST%\config.json" del "%DEST%\config.json"
powershell -NoProfile -Command "$s=(New-Object -ComObject WScript.Shell); $l=$s.CreateShortcut([Environment]::GetFolderPath('Startup')+'\Ascent Bases.lnk'); $l.TargetPath='%DEST%\AscentBases.exe'; $l.Arguments='--oculto'; $l.Save(); $d=$s.CreateShortcut([Environment]::GetFolderPath('Desktop')+'\Ascent Bases.lnk'); $d.TargetPath='%DEST%\AscentBases.exe'; $d.Save()"
echo.
echo Pronto. O programa vai abrir agora e passa a iniciar junto com o Windows.
echo Para abrir depois, use o atalho "Ascent Bases" na area de trabalho.
start "" "%DEST%\AscentBases.exe"
pause
