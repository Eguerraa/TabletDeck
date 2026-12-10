; Inno Setup script for the TabletDeck Windows app (the hub, its admin window and tray icon).
;   iscc /DVersion=2026.12.1 /DSource=..\..\out\app packaging\windows\TabletDeck.iss
; Source holds TabletDeck.exe, tabletdeck-hub.exe, tabletdeck-mirror.exe and LICENSE.
; The installer is not signed, so Windows SmartScreen warns once before it runs.

#ifndef Version
  #define Version "dev"
#endif
#ifndef Source
  #define Source "..\..\out\app"
#endif

[Setup]
AppId={{6F1D2C3B-8A4E-4F7B-9C2D-5E1A7B3C9D40}
AppName=TabletDeck
AppVersion={#Version}
AppVerName=TabletDeck {#Version}
AppPublisher=TabletDeck contributors
AppPublisherURL=https://github.com/Eguerraa/TabletDeck
AppSupportURL=https://github.com/Eguerraa/TabletDeck/issues
DefaultDirName={autopf}\TabletDeck
DefaultGroupName=TabletDeck
DisableProgramGroupPage=yes
LicenseFile={#Source}\LICENSE
OutputDir=..\..\out
OutputBaseFilename=TabletDeck-{#Version}-windows-setup
SetupIconFile=TabletDeck.ico
UninstallDisplayIcon={app}\TabletDeck.exe
UninstallDisplayName=TabletDeck
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0.17763
; Program Files and the firewall rule need administrator rights; the app itself runs as you.
PrivilegesRequired=admin
CloseApplications=yes
RestartApplications=no

[Files]
Source: "{#Source}\TabletDeck.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\tabletdeck-hub.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\tabletdeck-mirror.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\TabletDeck"; Filename: "{app}\TabletDeck.exe"
Name: "{autodesktop}\TabletDeck"; Filename: "{app}\TabletDeck.exe"; Tasks: desktopicon

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; Flags: unchecked

[Registry]
; The tray icon at sign-in. The hub itself starts from a Task Scheduler task that the app
; creates on its first launch, in your session.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "TabletDeck"; ValueData: """{app}\TabletDeck.exe"" --background"; Flags: uninsdeletevalue

[Run]
; Tablets, agents and the video reach the hub on private networks only.
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""TabletDeck hub"""; Flags: runhidden; StatusMsg: "Adding the firewall rule..."
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""TabletDeck hub"" dir=in action=allow program=""{app}\tabletdeck-hub.exe"" profile=private enable=yes"; Flags: runhidden
Filename: "{app}\TabletDeck.exe"; Description: "Open TabletDeck"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallRun]
Filename: "{sys}\schtasks.exe"; Parameters: "/End /TN ""TabletDeck hub"""; Flags: runhidden; RunOnceId: "EndHub"
Filename: "{sys}\schtasks.exe"; Parameters: "/Delete /TN ""TabletDeck hub"" /F"; Flags: runhidden; RunOnceId: "DeleteHub"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM TabletDeck.exe"; Flags: runhidden; RunOnceId: "KillApp"
Filename: "{sys}\taskkill.exe"; Parameters: "/F /IM tabletdeck-hub.exe"; Flags: runhidden; RunOnceId: "KillHub"
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""TabletDeck hub"""; Flags: runhidden; RunOnceId: "DeleteFirewall"

[Code]
// Stop the hub and the app before files are replaced (an update while they run).
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Exec(ExpandConstant('{sys}\schtasks.exe'), '/End /TN "TabletDeck hub"', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM tabletdeck-hub.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM tabletdeck-mirror.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Exec(ExpandConstant('{sys}\taskkill.exe'), '/F /IM TabletDeck.exe', '', SW_HIDE, ewWaitUntilTerminated, Code);
  Result := '';
end;

// After an update the hub task already exists: start it again with the new files.
procedure CurStepChanged(CurStep: TSetupStep);
var
  Code: Integer;
begin
  if CurStep = ssPostInstall then
    Exec(ExpandConstant('{sys}\schtasks.exe'), '/Run /TN "TabletDeck hub"', '', SW_HIDE, ewWaitUntilTerminated, Code);
end;
