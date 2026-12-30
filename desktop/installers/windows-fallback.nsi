; Cross-platform Windows installer for the same standalone server and launcher.
; Build with package-windows-nsis.sh and the tagged server binary.
Unicode true
RequestExecutionLevel user
SetCompressor /SOLID lzma

!include "MUI2.nsh"

Name "Fusion Photos"
OutFile "${OUTPUT_FILE}"
InstallDir "$LOCALAPPDATA\Fusion Photos"
InstallDirRegKey HKCU "Software\Fusion Photos" "InstallDir"
VIProductVersion "${PACKAGE_FILE_VERSION}"
VIAddVersionKey "ProductName" "Fusion Photos"
VIAddVersionKey "LegalCopyright" "Copyright (c) 2026 Rutvik Mehta"
VIAddVersionKey "FileDescription" "Fusion Photos Setup"
VIAddVersionKey "ProductVersion" "${PACKAGE_VERSION}"
VIAddVersionKey "FileVersion" "${PACKAGE_VERSION}"

!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_FUNCTION LaunchFusion
!define MUI_FINISHPAGE_RUN_TEXT "Open Fusion Photos"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

Function LaunchFusion
    ExecShell "open" "$WINDIR\System32\wscript.exe" '"$INSTDIR\windows-launcher.vbs"'
FunctionEnd

Function .onInit
    SetShellVarContext current
    ReadEnvStr $0 "PROCESSOR_ARCHITEW6432"
    StrCmp $0 "" 0 check_arch
    ReadEnvStr $0 "PROCESSOR_ARCHITECTURE"
check_arch:
!if "${PACKAGE_ARCH}" == "arm64"
    StrCmp $0 "ARM64" architecture_ok
!else
    StrCmp $0 "AMD64" architecture_ok
!endif
    MessageBox MB_ICONSTOP "This installer is for Windows ${PACKAGE_ARCH}. Download the installer for your computer's architecture."
    Abort
architecture_ok:
FunctionEnd

Section "Fusion Photos"
    SetOutPath "$INSTDIR"
    File /oname=fusion-photos-server.exe "${SERVER_BINARY}"
    File "windows-launcher.vbs"
    WriteUninstaller "$INSTDIR\uninstall.exe"
    CreateDirectory "$SMPROGRAMS\Fusion Photos"
    CreateShortCut "$SMPROGRAMS\Fusion Photos\Fusion Photos.lnk" "$WINDIR\System32\wscript.exe" '"$INSTDIR\windows-launcher.vbs"'
    CreateShortCut "$DESKTOP\Fusion Photos.lnk" "$WINDIR\System32\wscript.exe" '"$INSTDIR\windows-launcher.vbs"'
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "Fusion Photos" '"$WINDIR\System32\wscript.exe" "$INSTDIR\windows-launcher.vbs" --background'
    WriteRegStr HKCU "Software\Fusion Photos" "InstallDir" "$INSTDIR"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "DisplayName" "Fusion Photos"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "DisplayVersion" "${PACKAGE_VERSION}"
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "UninstallString" '"$INSTDIR\uninstall.exe"'
    WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "InstallLocation" "$INSTDIR"
    WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "NoModify" 1
    WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer" "NoRepair" 1
SectionEnd

Section "Uninstall"
    SetShellVarContext current
    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "Fusion Photos"
    DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FusionPhotosServer"
    DeleteRegKey HKCU "Software\Fusion Photos"
    Delete "$DESKTOP\Fusion Photos.lnk"
    Delete "$SMPROGRAMS\Fusion Photos\Fusion Photos.lnk"
    RMDir "$SMPROGRAMS\Fusion Photos"
    Delete /REBOOTOK "$INSTDIR\fusion-photos-server.exe"
    Delete "$INSTDIR\windows-launcher.vbs"
    Delete "$INSTDIR\uninstall.exe"
    RMDir "$INSTDIR"
SectionEnd
