Set objShell = CreateObject("WScript.Shell")
Set fso = CreateObject("Scripting.FileSystemObject")
projectDir = fso.GetParentFolderName(fso.GetParentFolderName(fso.GetParentFolderName(WScript.ScriptFullName)))
objShell.CurrentDirectory = projectDir
objShell.Run """" & projectDir & "\szu-reporter.exe"" --once --quiet", 0, False
