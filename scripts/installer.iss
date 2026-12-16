#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif

[Setup]
AppId={{6E0D5C3B-4B0E-4C57-9D0B-2C1C7E1A9F42}
AppName=chori
AppVersion={#AppVersion}
VersionInfoVersion={#AppVersion}
AppPublisher=chori
DefaultDirName={autopf}\chori
; The app itself needs admin, so ask once here instead of again at launch.
PrivilegesRequired=admin
UsedUserAreasWarning=no
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
DisableDirPage=no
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

[UninstallDelete]
Type: files; Name: "{userdesktop}\chori.lnk"

[Run]
Filename: "{app}\chori.exe"; Flags: nowait shellexec

[UninstallRun]
Filename: "{sys}\schtasks.exe"; Parameters: "/Delete /TN ChoriConnectStartup /F"; Flags: runhidden; RunOnceId: "startup"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM chori.exe"; Flags: runhidden; RunOnceId: "stop"

[Code]
const
  UninstallKey = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{6E0D5C3B-4B0E-4C57-9D0B-2C1C7E1A9F42}_is1';

var
  Installed: Boolean;

{ Versions up to 1.0.2 were registered per user. }
function Registered(const Name: String): String;
begin
  Result := '';
  if not RegQueryStringValue(HKCU, UninstallKey, Name, Result) then
    RegQueryStringValue(HKLM, UninstallKey, Name, Result);
  Result := RemoveQuotes(Result);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  I, Code: Integer;
  OldDir, OldUninstaller: String;
begin
  Result := '';
  if WizardSilent then
    for I := 1 to 150 do
    begin
      if not CheckForMutexes('Local\ChoriConnectSingleInstanceMutex') then
        break;
      Sleep(200);
    end;

  { Installing to another folder moves the app instead of leaving two copies. }
  OldDir := RemoveBackslash(Registered('InstallLocation'));
  OldUninstaller := Registered('UninstallString');
  if (OldDir <> '') and (CompareText(OldDir, RemoveBackslash(WizardDirValue)) <> 0) and FileExists(OldUninstaller) then
    Exec(OldUninstaller, '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

procedure RemovePerUserEntry;
var
  OldExe, NewExe: String;
begin
  if not RegQueryStringValue(HKCU, UninstallKey, 'UninstallString', OldExe) then
    exit;
  OldExe := RemoveQuotes(OldExe);
  RegQueryStringValue(HKLM, UninstallKey, 'UninstallString', NewExe);
  if (NewExe <> '') and (CompareText(OldExe, RemoveQuotes(NewExe)) <> 0) then
  begin
    DeleteFile(OldExe);
    DeleteFile(ChangeFileExt(OldExe, '.dat'));
    DeleteFile(ChangeFileExt(OldExe, '.msg'));
  end;
  RegDeleteKeyIncludingSubkeys(HKCU, UninstallKey);
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssPostInstall then
    RemovePerUserEntry;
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
