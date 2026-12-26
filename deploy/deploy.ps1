# Copy only binaries, deployment scripts and example configuration.
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Board,
    [string]$User = 'Fog',
    [string]$KeyPath,
    [string]$RemoteStage = '.local/share/szu-stage'
)
$ErrorActionPreference = 'Stop'
if ($RemoteStage -notmatch '^[a-zA-Z0-9_./-]+$' -or $RemoteStage.Contains('..')) { throw 'Invalid staging path' }
$repo = Split-Path -Parent $PSScriptRoot
$legacyKey = Join-Path $HOME '.ssh/id_ed25519_eaidk310_codex'
if (!$KeyPath -and (Test-Path -LiteralPath $legacyKey -PathType Leaf)) { $KeyPath = $legacyKey }
$options = @('-o','BatchMode=yes','-o','StrictHostKeyChecking=accept-new')
if ($KeyPath) { $options += @('-i',$KeyPath) }
$target = "$User@$Board"
$machine = & ssh @options $target 'uname -m'
if ($LASTEXITCODE -ne 0) { throw 'SSH failed' }
$arch = switch ($machine) {
    'x86_64' {'amd64'}
    'aarch64' {'arm64'}
    'armv7l' {'armv7'}
    default {throw "Unsupported CPU $machine"}
}
$binary = "dist/szu-reporter-linux-$arch"
$files = @($binary,'docs/config.example.json','deploy/run-once.sh','deploy/board-install.sh',
    'deploy/install-cron.sh','deploy/egress-install.sh','deploy/egress-start.sh',
    'deploy/egress-stop.sh','deploy/egress-status.sh')
foreach ($name in $files) {
    if (-not (Test-Path -LiteralPath (Join-Path $repo $name) -PathType Leaf)) { throw "Missing $name" }
}
& ssh @options $target "mkdir -p '$RemoteStage/deploy' '$RemoteStage/docs'"
if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare stage' }
foreach ($name in $files) {
    $rel = if ($name -eq $binary) { 'szu-reporter' } else { $name }
    & scp @options (Join-Path $repo $name) "${target}:$RemoteStage/$rel"
    if ($LASTEXITCODE -ne 0) { throw "Upload failed: $name" }
}
& ssh @options $target "bash '$RemoteStage/deploy/board-install.sh' '$RemoteStage'"
if ($LASTEXITCODE -ne 0) { throw 'Installation failed' }
& ssh @options $target 'bash $HOME/.local/lib/szu-egress/status.sh'
