; The Windows installer of pn-device-sim (NSIS 3). packaging/build.sh passes VERSION, ARCH
; (x64 or arm64), SRC (the folder with pn-device-sim.exe, notice.txt and LICENSES) and OUT.
Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
!include "LogicLib.nsh"

Name "pn-device-sim"
OutFile "${OUT}"
InstallDir "$PROGRAMFILES64\pn-device-sim"
RequestExecutionLevel admin
SetCompressor /SOLID lzma

!define REG "Software\Microsoft\Windows\CurrentVersion\Uninstall\pn-device-sim"
!define MUI_ICON "${SRC}/app.ico"
!define MUI_UNICON "${SRC}/app.ico"
!define MUI_LICENSEPAGE_CHECKBOX
!insertmacro MUI_PAGE_LICENSE "${SRC}/notice.txt"
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\pn-device-sim.exe"
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "German"

Function .onInit
  ${If} ${RunningX64}
    SetRegView 64
  ${EndIf}
FunctionEnd

Section "pn-device-sim" SecMain
  SectionIn RO
  SetShellVarContext all
  nsExec::Exec 'taskkill /im pn-device-sim.exe /f' ; (an update replaces the running app)
  SetOutPath "$INSTDIR"
  File "${SRC}/pn-device-sim.exe"
  File "${SRC}/app.ico"
  File "${SRC}/notice.txt"
  SetOutPath "$INSTDIR\LICENSES"
  File "${SRC}/LICENSES/*.txt"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  CreateShortcut "$SMPROGRAMS\pn-device-sim.lnk" "$INSTDIR\pn-device-sim.exe" "" "$INSTDIR\app.ico"
  ; a PLC reaches a station on the computer's own address through the firewall
  nsExec::Exec 'netsh advfirewall firewall delete rule name="pn-device-sim"'
  nsExec::Exec 'netsh advfirewall firewall add rule name="pn-device-sim" dir=in action=allow program="$INSTDIR\pn-device-sim.exe" enable=yes'
  WriteRegStr HKLM "${REG}" "DisplayName" "pn-device-sim"
  WriteRegStr HKLM "${REG}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${REG}" "DisplayIcon" "$INSTDIR\app.ico"
  WriteRegStr HKLM "${REG}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${REG}" "InstallLocation" "$INSTDIR"
  WriteRegDWORD HKLM "${REG}" "NoModify" 1
  WriteRegDWORD HKLM "${REG}" "NoRepair" 1
  ; real networks need a packet capture driver (not part of pn-device-sim); the demo network does not
  ${DisableX64FSRedirection}
  StrCpy $0 0 ; (wpcap.dll in the system folder or one of its folders)
  ${If} ${FileExists} "$SYSDIR\wpcap.dll"
    StrCpy $0 1
  ${Else}
    FindFirst $1 $2 "$SYSDIR\*"
    ${DoWhile} $2 != ""
      ${If} ${FileExists} "$SYSDIR\$2\wpcap.dll"
        StrCpy $0 1
        ${ExitDo}
      ${EndIf}
      FindNext $1 $2
    ${Loop}
    FindClose $1
  ${EndIf}
  ${If} $0 == 0
    MessageBox MB_ICONINFORMATION|MB_OK "No packet capture driver providing wpcap.dll was found. pn-device-sim runs its demo network without one; for a real network, install such a driver and observe its license." /SD IDOK
  ${EndIf}
  ${EnableX64FSRedirection}
SectionEnd

Section /o "Start with Windows" SecAutostart
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "pn-device-sim" '"$INSTDIR\pn-device-sim.exe"'
SectionEnd

Section "Uninstall"
  SetShellVarContext all
  nsExec::Exec 'taskkill /im pn-device-sim.exe /f'
  nsExec::Exec 'netsh advfirewall firewall delete rule name="pn-device-sim"'
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "pn-device-sim"
  Delete "$SMPROGRAMS\pn-device-sim.lnk"
  RMDir /r "$INSTDIR\LICENSES"
  Delete "$INSTDIR\pn-device-sim.exe"
  Delete "$INSTDIR\app.ico"
  Delete "$INSTDIR\notice.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  SetRegView 64
  DeleteRegKey HKLM "${REG}"
SectionEnd
