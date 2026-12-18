# Run as the desktop user after provisioning ~/.superagent.
param([Parameter(Mandatory=$true)][string]$Binary)
$ErrorActionPreference = 'Stop'
$Base = Join-Path $env:USERPROFILE '.superagent'
$Target = Join-Path $Base 'superagent.exe'
$Name = 'SuperAgentDemoNode'
foreach ($item in @('device', 'known_hosts', 'config.json')) {
    if (-not (Test-Path (Join-Path $Base $item))) { throw "Missing $item" }
}
$identity = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$existing = Get-ScheduledTask -TaskName $Name -ErrorAction SilentlyContinue
if ($existing) {
    if ($existing.Actions[0].Execute -ne $Target) { throw 'Name is already in use' }
    Stop-ScheduledTask -TaskName $Name
    Start-Sleep -Seconds 2
}
Copy-Item -LiteralPath $Binary -Destination $Target -Force
$action = New-ScheduledTaskAction -Execute $Target -Argument 'serve --background' -WorkingDirectory $Base
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $identity
$user = New-ScheduledTaskPrincipal -UserId $identity -LogonType Interactive -RunLevel Limited
$settings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -RestartCount 4 -RestartInterval (New-TimeSpan -Minutes 1)
Register-ScheduledTask -TaskName $Name -Action $action -Trigger $trigger -Principal $user -Settings $settings -Description 'SuperAgent personal device connection and loopback UI' -Force | Out-Null
Start-ScheduledTask -TaskName $Name
Get-ScheduledTask -TaskName $Name | Select-Object TaskName,State
& $Target version
