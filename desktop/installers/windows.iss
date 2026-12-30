#ifndef ServerBinary
  #error Specify /DServerBinary with the path to the built server executable
#endif
#ifndef OutputDirectory
  #define OutputDirectory "."
#endif
#ifndef PackageVersion
  #define PackageVersion "0.2.0"
#endif
#ifndef PackageArchitecture
  #define PackageArchitecture "x64compatible"
#endif
#ifndef PackageName
  #define PackageName "fusion-photos-windows-amd64-setup"
#endif

[Setup]
AppId=FusionPhotosServer
AppName=Fusion Photos
AppVersion={#PackageVersion}
DefaultDirName={localappdata}\Fusion Photos
DefaultGroupName=Fusion Photos
PrivilegesRequired=lowest
ArchitecturesAllowed={#PackageArchitecture}
OutputDir={#OutputDirectory}
OutputBaseFilename={#PackageName}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes

[Files]
Source: "{#ServerBinary}"; DestDir: "{app}"; DestName: "fusion-photos-server.exe"; Flags: ignoreversion
Source: "windows-launcher.vbs"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\Fusion Photos"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\windows-launcher.vbs"""
Name: "{userdesktop}\Fusion Photos"; Filename: "{sys}\wscript.exe"; Parameters: """{app}\windows-launcher.vbs"""

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "Fusion Photos"; ValueData: """{sys}\wscript.exe"" ""{app}\windows-launcher.vbs"" --background"; Flags: uninsdeletevalue

[Run]
Filename: "{sys}\wscript.exe"; Parameters: """{app}\windows-launcher.vbs"""; Description: "Open Fusion Photos"; Flags: postinstall nowait skipifsilent
