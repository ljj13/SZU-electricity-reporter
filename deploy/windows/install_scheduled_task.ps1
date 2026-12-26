param(
    [string]$ExePath,
    [ValidateRange(0, 23)]
    [int]$DailyHour = 9
)

$ErrorActionPreference = 'Stop'
$taskName = 'SZU Electricity Reporter'
$projectDir = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
if (-not $ExePath) { $ExePath = Join-Path $projectDir 'szu-reporter.exe' }
$ExePath = (Resolve-Path -LiteralPath $ExePath).Path
$action = New-ScheduledTaskAction -Execute $ExePath -Argument '--once --quiet' -WorkingDirectory (Split-Path -Parent $ExePath)

$currentUser = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$triggers = @(
    New-ScheduledTaskTrigger -AtLogOn -User $currentUser
    New-ScheduledTaskTrigger -Daily -At ([datetime]::Today.AddHours($DailyHour))
)
$settings = New-ScheduledTaskSettingsSet `
    -MultipleInstances IgnoreNew `
    -StartWhenAvailable `
    -ExecutionTimeLimit (New-TimeSpan -Minutes 30) `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries
$principal = New-ScheduledTaskPrincipal `
    -UserId $currentUser `
    -LogonType Interactive `
    -RunLevel Limited

Register-ScheduledTask `
    -TaskName $taskName `
    -Action $action `
    -Trigger $triggers `
    -Settings $settings `
    -Principal $principal `
    -Description 'Queries dorm electricity at logon and once per day.' `
    -Force | Out-Null

$startup = [Environment]::GetFolderPath('Startup')
$legacyShortcut = Join-Path $startup 'szu-electricity-reporter.lnk'
if (Test-Path -LiteralPath $legacyShortcut) {
    Remove-Item -LiteralPath $legacyShortcut -Force
}

Write-Host "Scheduled task installed: $taskName"
Write-Host "Triggers: at logon and daily at $($DailyHour.ToString('00')):00"
Write-Host 'The legacy Startup shortcut has been removed.'
