; ZeoKeel Windows installer (NSIS). Built by `make package-windows-installer`, which
; renders build/icons/zeokeel.ico from logo/*.svg first: the icon in this script,
; the icon in the exe resource and the icon on the shortcut are the same artwork.
;
; Scope: a per-user install under
; %LOCALAPPDATA%\Programs\ZeoKeel. The shell is a per-user application and its
; manifest asks for asInvoker (packaging/windows/wails.exe.manifest), so the
; installer never elevates either — `RequestExecutionLevel user`.
;
; Definitions the build passes in (-D):
;   VERSION      the release version, e.g. 0.7.1
;   VERSION4     the four-part file version, e.g. 0.7.1.0
;   STAGE        directory holding ZeoKeel.exe, zeokeel.exe, zeokeel.ico
;   ICON         path to the rendered .ico
;   OUT          output installer path
;   LICENCE      licence text shown on the licence page

Unicode true
SetCompressor /SOLID lzma
Name "ZeoKeel"
Caption "ZeoKeel ${VERSION} Setup"
BrandingText "ZeoKeel ${VERSION}"

!include "MUI2.nsh"
!include "FileFunc.nsh"

VIProductVersion "${VERSION4}"
VIAddVersionKey "ProductName" "ZeoKeel"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "ZeoKeel desktop installer"
VIAddVersionKey "CompanyName" "ZeoKeel"
VIAddVersionKey "LegalCopyright" "MIT; portions (c) DeepSeek Harness contributors"
VIAddVersionKey "OriginalFilename" "ZeoKeel-Setup-${VERSION}.exe"

!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\ZeoKeel"
!define APP_KEY "Software\ZeoKeel"

OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\ZeoKeel"
InstallDirRegKey HKCU "${APP_KEY}" "InstallDir"
RequestExecutionLevel user

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\ZeoKeel.exe"
!define MUI_FINISHPAGE_RUN_TEXT "启动 ZeoKeel"
!define MUI_FINISHPAGE_NOREBOOTSUPPORT

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_LICENSE "${LICENCE}"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

Section "ZeoKeel" SecMain
  SectionIn RO
  SetOutPath "$INSTDIR"
  ; A running shell holds its own exe open: stopping it is what makes an
  ; upgrade in place work without asking the operator to close anything.
  nsExec::Exec 'taskkill /F /IM ZeoKeel.exe'
  Pop $0
  File "${STAGE}\ZeoKeel.exe"
  ; The CLI shares the shell's host code; the installer carries it as the
  ; `zeokeel` command so `zeokeel web` works from a terminal.
  File "/oname=zeokeel.exe" "${STAGE}\zeokeel-cli.exe"
  File "${STAGE}\zeokeel.ico"

  ; Add or Remove Programs entry, so an uninstall is discoverable.
  WriteRegStr HKCU "${APP_KEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "ZeoKeel"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "ZeoKeel"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\ZeoKeel.exe"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"

  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Desktop shortcut: the icon is the rendered artwork, not a generic one.
  CreateShortCut "$DESKTOP\ZeoKeel.lnk" "$INSTDIR\ZeoKeel.exe" "" "$INSTDIR\zeokeel.ico" 0 \
    SW_SHOWNORMAL "" "ZeoKeel - 本地优先的 AI 工作站"

  ; Start menu folder with the app and its uninstaller.
  CreateDirectory "$SMPROGRAMS\ZeoKeel"
  CreateShortCut "$SMPROGRAMS\ZeoKeel\ZeoKeel.lnk" "$INSTDIR\ZeoKeel.exe" "" "$INSTDIR\zeokeel.ico" 0
  CreateShortCut "$SMPROGRAMS\ZeoKeel\卸载 ZeoKeel.lnk" "$INSTDIR\Uninstall.exe"
SectionEnd

Section "Uninstall"
  nsExec::Exec 'taskkill /F /IM ZeoKeel.exe'
  Pop $0
  Delete "$DESKTOP\ZeoKeel.lnk"
  Delete "$SMPROGRAMS\ZeoKeel\ZeoKeel.lnk"
  Delete "$SMPROGRAMS\ZeoKeel\卸载 ZeoKeel.lnk"
  RMDir "$SMPROGRAMS\ZeoKeel"
  Delete "$INSTDIR\ZeoKeel.exe"
  Delete "$INSTDIR\zeokeel.exe"
  Delete "$INSTDIR\zeokeel.ico"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${UNINST_KEY}"
  ; InstallDir is kept: an upgrade reads it back, and so does a bug report.
  DeleteRegValue HKCU "${APP_KEY}" "InstallDir"
  DeleteRegKey /ifempty HKCU "${APP_KEY}"
  ; The operator's data (~/.zeokeel and the projects) is deliberately kept.
SectionEnd