#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif

[Setup]
AppId={{6E0D5C3B-4B0E-4C57-9D0B-2C1C7E1A9F42}
AppName=chori
AppVersion={#AppVersion}
VersionInfoVersion={#AppVersion}
AppPublisher=chori
DefaultDirName={localappdata}\Programs\chori
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
DisableDirPage=yes
DisableProgramGroupPage=yes
DisableReadyPage=yes
CloseApplications=force
RestartApplications=no
SetupIconFile=..\app\windows\runner\resources\app_icon.ico
UninstallDisplayIcon={app}\chori.exe
WizardStyle=modern
Compression=lzma2/max
SolidCompression=yes
OutputDir=..\dist
OutputBaseFilename=chori-windows
#ifdef Sign
SignTool=sign
SignedUninstaller=yes
#endif

[Files]
Source: "..\app\build\windows\x64\runner\Release\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs
Source: "..\core\driver\*"; DestDir: "{app}\driver"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\chori"; Filename: "{app}\chori.exe"
Name: "{userdesktop}\chori"; Filename: "{app}\chori.exe"; Check: not WizardSilent

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: none; ValueName: "ChoriConnect"; Flags: uninsdeletevalue

[Run]
Filename: "{app}\chori.exe"; Flags: nowait shellexec

[UninstallRun]
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM chori.exe"; Flags: runhidden; RunOnceId: "stop"

[Code]
var
  Installed: Boolean;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  I: Integer;
begin
  Result := '';
  if WizardSilent then
    for I := 1 to 150 do
    begin
      if not CheckForMutexes('Local\ChoriConnectSingleInstanceMutex') then
        break;
      Sleep(200);
    end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssDone then
    Installed := True;
end;

{ Reopen the old version when a silent update fails. }
procedure DeinitializeSetup;
var
  Code: Integer;
  Exe: String;
begin
  Exe := ExpandConstant('{param:DIR|}') + '\chori.exe';
  if not Installed and WizardSilent and FileExists(Exe) then
    ShellExec('', Exe, '', '', SW_SHOWNORMAL, ewNoWait, Code);
end;
