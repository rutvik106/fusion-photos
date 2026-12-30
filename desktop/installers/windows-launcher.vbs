Option Explicit
Dim shell, fso, folder, args, background, attempt, http, ready
Set shell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
folder = fso.GetParentFolderName(WScript.ScriptFullName)
Set args = WScript.Arguments
background = False
If args.Count > 0 Then background = (args(0) = "--background")

Function ServerReady()
    On Error Resume Next
    Set http = CreateObject("WinHttp.WinHttpRequest.5.1")
    http.SetTimeouts 1000, 1000, 1000, 1000
    http.Open "GET", "http://localhost:8080/v1/server/info", False
    http.Send
    ServerReady = False
    If Err.Number = 0 Then
        If http.Status = 200 Then ServerReady = (InStr(http.ResponseText, """setupCompleted""") > 0)
    End If
    On Error GoTo 0
End Function

If Not ServerReady() Then
    shell.Run """" & folder & "\fusion-photos-server.exe""", 0, False
End If
If background Then WScript.Quit 0
For attempt = 1 To 30
    If ServerReady() Then
        shell.Run "http://localhost:8080", 1, False
        WScript.Quit 0
    End If
    WScript.Sleep 1000
Next
MsgBox "Fusion Photos could not start. Check whether another app uses port 8080 and that Fusion Photos is allowed on private networks.", vbExclamation, "Fusion Photos"
