; Inno Setup script for the TabletDeck Windows app: the hub or an agent, with its window and tray icon.
;   iscc /DVersion=2026.12.1 /DSource=..\..\out\app packaging\windows\TabletDeck.iss
; Source holds TabletDeck.exe, tabletdeck-hub.exe, tabletdeck-mirror.exe, tabletdeck-system.exe and LICENSE.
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
Source: "{#Source}\tabletdeck-system.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Source}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\TabletDeck"; Filename: "{app}\TabletDeck.exe"
Name: "{autodesktop}\TabletDeck"; Filename: "{app}\TabletDeck.exe"; Tasks: desktopicon

[Tasks]
Name: "desktopicon"; Description: "Create a desktop shortcut"; Flags: unchecked

[Registry]
; The tray icon at sign-in. The hub or the agent itself starts from a Task Scheduler task that
; the app creates on its first launch, in your session.
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "TabletDeck"; ValueData: """{app}\TabletDeck.exe"" --background"; Flags: uninsdeletevalue

[Run]
; Tablets, agents and the video reach the hub (or the agent's video) on private networks only.
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""TabletDeck hub"""; Flags: runhidden; StatusMsg: "Adding the firewall rule..."
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall add rule name=""TabletDeck hub"" dir=in action=allow program=""{app}\tabletdeck-hub.exe"" profile=private enable=yes"; Flags: runhidden
Filename: "{app}\TabletDeck.exe"; Parameters: "--setup {code:RoleParam}"; Description: "Open TabletDeck"; Flags: nowait postinstall skipifsilent runasoriginaluser

[UninstallRun]
Filename: "{sys}\netsh.exe"; Parameters: "advfirewall firewall delete rule name=""TabletDeck hub"""; Flags: runhidden; RunOnceId: "DeleteFirewall"

[Code]
var
  RolePage: TInputOptionWizardPage;

function PowerShell(Command: String): Integer;
var
  Code: Integer;
begin
  Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
    '-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "' + Command + '"',
    '', SW_HIDE, ewWaitUntilTerminated, Code);
  Result := Code;
end;

// Stops this app's programs. Only the ones in its folder: an agent installed elsewhere with
// install.ps1 has the same file name as TabletDeck.exe, as far as Windows is concerned.
procedure StopOurPrograms;
begin
  PowerShell('Get-Process | Where-Object { $_.Path -like ''' + ExpandConstant('{app}') + '\*'' } | Stop-Process -Force');
end;

// The hub or an agent. The app keeps the choice in %APPDATA%\tabletdeck\app.json; on an update
// the page starts on the current one.
procedure InitializeWizard;
var
  App: AnsiString;
begin
  RolePage := CreateInputOptionPage(wpSelectDir, 'How will this PC use TabletDeck?',
    'You can change this later from the TabletDeck icon next to the clock.',
    'Choose one:', True, False);
  RolePage.Add('As the hub: tablets connect to this PC, and your other computers join it');
  RolePage.Add('As an agent: this PC joins a hub that runs on another computer, such as your Mac');
  RolePage.SelectedValueIndex := 0;
  if LoadStringFromFile(ExpandConstant('{userappdata}\tabletdeck\app.json'), App) then begin
    if Pos('"agent"', App) > 0 then RolePage.SelectedValueIndex := 1;
  end else if FileExists(ExpandConstant('{userappdata}\tabletdeck\agent.json')) then
    RolePage.SelectedValueIndex := 1;
end;

function RoleParam(Param: String): String;
begin
  if RolePage.SelectedValueIndex = 1 then Result := 'agent' else Result := 'hub';
end;

// Stop the app before files are replaced (an update while it runs).
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopOurPrograms;
  Result := '';
end;

// After an update the task for the chosen role already exists: start it again with the new
// files. On a first install the app creates it when it opens.
procedure CurStepChanged(CurStep: TSetupStep);
var
  Code: Integer;
begin
  if CurStep = ssPostInstall then begin
    if RoleParam('') = 'agent' then
      Exec(ExpandConstant('{sys}\schtasks.exe'), '/Run /TN "TabletDeck agent"', '', SW_HIDE, ewWaitUntilTerminated, Code)
    else
      Exec(ExpandConstant('{sys}\schtasks.exe'), '/Run /TN "TabletDeck hub"', '', SW_HIDE, ewWaitUntilTerminated, Code);
  end;
end;

// Uninstall: remove the sign-in tasks this app made (not an agent set up with install.ps1),
// then stop its programs. Settings in %APPDATA%\tabletdeck stay.
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then begin
    PowerShell('Get-ScheduledTask -TaskName ''TabletDeck hub'',''TabletDeck agent'' -ErrorAction SilentlyContinue | ' +
      'Where-Object { ($_.Actions.Arguments -join '' '') -like ''*' + ExpandConstant('{app}') + '*'' } | ' +
      'ForEach-Object { Stop-ScheduledTask -TaskName $_.TaskName; Unregister-ScheduledTask -TaskName $_.TaskName -Confirm:$false }');
    StopOurPrograms;
  end;
end;
