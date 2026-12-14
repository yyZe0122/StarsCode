Unicode true
RequestExecutionLevel user
CRCCheck force
AllowSkipFiles off
SetCompressor lzma

!include "x64.nsh"
!include "WordFunc.nsh"
!define PRODUCT "StarsCode Desktop"
!define KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\StarsCodeDesktop"
!define LINK "$SMPROGRAMS\StarsCode Desktop.lnk"
!define WEBVIEW "Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

Name "${PRODUCT} ${VERSION}"
OutFile "${OUTPUT}"
Page instfiles
UninstPage instfiles
LoadLanguageFile "${NSISDIR}\Contrib\Language files\SimpChinese.nlf"
VIProductVersion "${NUMERIC_VERSION}"
VIAddVersionKey /LANG=2052 "ProductName" "${PRODUCT}"
VIAddVersionKey /LANG=2052 "FileDescription" "${PRODUCT} Setup (Windows x64)"
VIAddVersionKey /LANG=2052 "LegalCopyright" "StarsCode contributors"
VIAddVersionKey /LANG=2052 "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=2052 "ProductVersion" "${VERSION}"

!macro Fail text
    MessageBox MB_ICONSTOP|MB_OK "${text}" /SD IDOK
    SetErrorLevel 2
    Abort
!macroend

!macro Initialize action
    SetShellVarContext current
    ${If} $LOCALAPPDATA == ""
    ${OrIf} $SMPROGRAMS == ""
        !insertmacro Fail "无法获取当前用户的本地应用目录或开始菜单目录。"
    ${EndIf}
    ; Never accept a command-line /D override or an uninstaller's caller-supplied path.
    StrCpy $INSTDIR "$LOCALAPPDATA\Programs\StarsCode Desktop"
    ${IfNot} ${IsNativeAMD64}
        !insertmacro Fail "StarsCode 桌面版需要 Windows x64。"
    ${EndIf}
    SetRegView 64
    ; Keep the mutex handle open until process exit.
    System::Call 'kernel32::CreateMutexW(p 0, i 0, w "Local\StarsCodeDesktopSetup") p.r0 ?e'
    Pop $1
    ${If} $0 == 0
    ${OrIf} $1 == 183
        !insertmacro Fail "无法独占安装目录。请等待其他安装或卸载完成。"
    ${EndIf}
    MessageBox MB_OKCANCEL|MB_ICONINFORMATION "即将${action} ${PRODUCT} ${VERSION}。$\r$\n$INSTDIR$\r$\n$\r$\n请先结束活动轮，退出所有桌面窗口，等待桌面 Core 正常退出后再继续。" /SD IDCANCEL IDOK +2
    Abort
!macroend

Function .onInit
    !insertmacro Initialize "安装或更新"
FunctionEnd

Function un.onInit
    !insertmacro Initialize "卸载"
FunctionEnd

; OPEN_EXISTING with write and delete access, no sharing, never truncates a file.
!macro CheckFile path
    StrCpy $0 "${path}"
    System::Call 'kernel32::CreateFileW(w r0, i 0x40010000, i 0, p 0, i 3, i 0, p 0) p.r1 ?e'
    Pop $2
    ${If} $1 = -1
        ${If} $2 != 2
        ${AndIf} $2 != 3
            !insertmacro Fail "文件被占用或无权修改，请关闭客户端并等待 Core 退出后重试。$\r$\n$0"
        ${EndIf}
    ${Else}
        System::Call 'kernel32::CloseHandle(p r1)'
    ${EndIf}
!macroend

!macro CheckFiles
    !insertmacro CheckFile "$INSTDIR\starscode-desktop.exe"
    !insertmacro CheckFile "$INSTDIR\starscode.exe"
    !insertmacro CheckFile "$INSTDIR\LICENSE"
    !insertmacro CheckFile "$INSTDIR\Uninstall.exe"
    !insertmacro CheckFile "${LINK}"
!macroend

; The machine-wide EdgeUpdate key is in the 32-bit view on x64.
Function DetectWebView
    SetRegView 32
    ReadRegStr $0 HKLM "${WEBVIEW}" "pv"
    ${VersionCompare} "$0" "0.0.0.0" $1
    ${If} $1 != 1
        ReadRegStr $0 HKCU "${WEBVIEW}" "pv"
        ${VersionCompare} "$0" "0.0.0.0" $1
    ${EndIf}
    SetRegView 64
    ClearErrors
FunctionEnd

Function EnsureWebView
    Call DetectWebView
    ${If} $1 == 1
        Return
    ${EndIf}
    MessageBox MB_OKCANCEL|MB_ICONINFORMATION "缺少 Microsoft Edge WebView2 运行时，将从微软在线下载并安装。" /SD IDCANCEL IDOK +2
    Abort
    InitPluginsDir
    SetOutPath "$PLUGINSDIR"
    IfErrors failed
    File "webview2.ps1"
    IfErrors failed
    ExecWait '"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy RemoteSigned -File "$PLUGINSDIR\webview2.ps1"' $0
    IfErrors failed
    StrCmp $0 0 0 failed
    Call DetectWebView
    StrCmp $1 1 0 failed
    Return
  failed:
    !insertmacro Fail "WebView2 下载、微软签名验证或安装失败。请检查网络，或从微软官网安装 Evergreen WebView2 Runtime 后重试。"
FunctionEnd

; Only remove staging files created by this invocation.
Var Staged
Function .onInstFailed
    ${If} $Staged == 1
        SetOutPath "$INSTDIR"
        Delete "$INSTDIR\.install\starscode.exe"
        Delete "$INSTDIR\.install\starscode-desktop.exe"
        Delete "$INSTDIR\.install\LICENSE"
        Delete "$INSTDIR\.install\Uninstall.exe"
        RMDir "$INSTDIR\.install"
    ${EndIf}
FunctionEnd

!macro Publish name
    StrCpy $0 "$INSTDIR\.install\${name}"
    StrCpy $1 "$INSTDIR\${name}"
    System::Call 'kernel32::MoveFileExW(w r0, w r1, i 1) i.r2'
    IntCmp $2 0 failed
!macroend

Section "Install"
    ReadRegStr $0 HKCU "${KEY}" "InstallLocation"
    StrCmp $0 "$INSTDIR" owned
    StrCmp $0 "" 0 conflict
    IfFileExists "$INSTDIR\starscode.exe" conflict
    IfFileExists "$INSTDIR\starscode-desktop.exe" conflict
    IfFileExists "$INSTDIR\LICENSE" conflict
    IfFileExists "$INSTDIR\Uninstall.exe" conflict
    IfFileExists "${LINK}" conflict
  owned:
    Call EnsureWebView
    CreateDirectory "$INSTDIR"
    IfErrors failed
    StrCpy $0 "$INSTDIR\.install"
    System::Call 'kernel32::CreateDirectoryW(w r0, p 0) i.r1'
    IntCmp $1 0 conflict
    StrCpy $Staged 1
    SetOutPath "$INSTDIR\.install"
    IfErrors failed
    File "/oname=starscode.exe" "${CORE}"
    File "/oname=starscode-desktop.exe" "${DESKTOP}"
    File "..\..\LICENSE"
    WriteUninstaller "$INSTDIR\.install\Uninstall.exe"
    IfErrors failed
    SetOutPath "$INSTDIR"
    IfErrors failed
    !insertmacro CheckFiles

    ; Register ownership for retries. Publish the desktop entry point last so
    ; even a failed replacement cannot leave it beside a different Core.
    ClearErrors
    WriteRegStr HKCU "${KEY}" "InstallLocation" "$INSTDIR"
    IfErrors failed
    !insertmacro Publish "Uninstall.exe"
    !insertmacro Publish "LICENSE"
    Delete "$INSTDIR\starscode-desktop.exe"
    IfErrors failed
    IfFileExists "$INSTDIR\starscode-desktop.exe" failed
    !insertmacro Publish "starscode.exe"
    Rename "$INSTDIR\.install\starscode-desktop.exe" "$INSTDIR\starscode-desktop.exe"
    IfErrors failed
    RMDir "$INSTDIR\.install"
    IfErrors failed
    StrCpy $Staged 0
    CreateShortcut "${LINK}" "$INSTDIR\starscode-desktop.exe"
    IfErrors failed
    WriteRegStr HKCU "${KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
    WriteRegStr HKCU "${KEY}" "DisplayIcon" "$INSTDIR\starscode-desktop.exe"
    WriteRegDWORD HKCU "${KEY}" "NoModify" 1
    WriteRegDWORD HKCU "${KEY}" "NoRepair" 1
    WriteRegStr HKCU "${KEY}" "DisplayName" "${PRODUCT}"
    IfErrors failed
    WriteRegStr HKCU "${KEY}" "DisplayVersion" "${VERSION}"
    IfErrors failed
    Goto done
  conflict:
    !insertmacro Fail "目标目录、快捷方式或注册信息存在冲突，请先检查并保留已有文件。$\r$\n$INSTDIR"
  failed:
    !insertmacro Fail "安装未完成。请检查目录权限、可用空间和文件占用，退出客户端并等待 Core 结束后重新运行完整安装包。"
  done:
SectionEnd

Section "Uninstall"
    ReadRegStr $0 HKCU "${KEY}" "InstallLocation"
    StrCmp $0 "$INSTDIR" 0 failed
    !insertmacro CheckFiles
    ClearErrors
    Delete "$INSTDIR\starscode-desktop.exe"
    IfErrors failed
    Delete "$INSTDIR\starscode.exe"
    IfErrors failed
    Delete "$INSTDIR\LICENSE"
    Delete "${LINK}"
    IfErrors failed
    Delete "$INSTDIR\Uninstall.exe"
    IfErrors failed
    DeleteRegKey HKCU "${KEY}"
    IfErrors failed
    ; Leave nonempty directories and all other files intact.
    RMDir "$INSTDIR"
    ClearErrors
    Goto done
  failed:
    !insertmacro Fail "卸载未完成。请检查安装目录、文件占用和当前用户的卸载注册信息。"
  done:
SectionEnd
