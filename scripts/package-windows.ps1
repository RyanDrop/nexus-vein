[CmdletBinding()]
param(
    [string] $OutputPath = (Join-Path $PSScriptRoot '../release/NexusVein-windows-amd64')
)

$ErrorActionPreference = 'Stop'
$source = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '..')).ProviderPath
$output = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
$parent = Split-Path -Parent $output
if (Test-Path -LiteralPath $output) {
    throw "O destino já existe. Escolha outra pasta: $output"
}
[IO.Directory]::CreateDirectory($parent) | Out-Null
$staging = Join-Path $parent ('.nexusvein-build-' + [Guid]::NewGuid().ToString('N'))
[IO.Directory]::CreateDirectory($staging) | Out-Null

$oldTarget = @{}
foreach ($key in @('GOOS', 'GOARCH', 'CGO_ENABLED')) {
    $oldTarget[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

Push-Location -LiteralPath $source
try {
    npm --prefix ui ci --no-audit --no-fund
    if ($LASTEXITCODE -ne 0) { throw 'A instalação das dependências Angular falhou.' }
    npm --prefix ui run build
    if ($LASTEXITCODE -ne 0) { throw 'O build Angular falhou.' }

    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $binary = Join-Path $staging 'NexusVein.exe'
    go build -trimpath -ldflags '-s -w' -o $binary ./cmd/nexusvein
    if ($LASTEXITCODE -ne 0) { throw 'O build do executável Go falhou.' }

    Copy-Item -LiteralPath 'packaging/windows/Abrir-NexusVein.cmd','packaging/windows/LEIA-ME.md','LICENSE' -Destination $staging
    $skillDirectory = Join-Path $staging 'skills/nexusvein-analysis'
    [IO.Directory]::CreateDirectory($skillDirectory) | Out-Null
    Copy-Item -LiteralPath 'skills/nexusvein-analysis/SKILL.md' -Destination $skillDirectory

    $notices = [System.Text.StringBuilder]::new()
    $goRoot = go env GOROOT
    if ($LASTEXITCODE -ne 0) { throw 'Não foi possível identificar a licença do runtime Go.' }
    [void] $notices.AppendLine('=== Go ===').AppendLine([IO.File]::ReadAllText((Join-Path $goRoot 'LICENSE')))
    $modules = go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}|{{.Version}}|{{.Dir}}{{end}}{{end}}' ./cmd/nexusvein
    if ($LASTEXITCODE -ne 0) { throw 'Não foi possível listar as dependências Go.' }
    foreach ($mod in ($modules | Where-Object { $_ } | Sort-Object -Unique)) {
        $name, $version, $directory = $mod -split '\|', 3
        $licenses = @(Get-ChildItem -LiteralPath $directory -File | Where-Object Name -Match '^(LICENSE|NOTICE|COPYING)([.-]|$)')
        if ($licenses.Count -eq 0) { throw "Licença ausente para $name $version." }
        foreach ($license in $licenses) {
            [void] $notices.AppendLine("=== $name $version / $($license.Name) ===").AppendLine([IO.File]::ReadAllText($license.FullName))
        }
    }
    foreach ($fontLicense in @('LICENSE-Barlow.txt', 'LICENSE-JetBrainsMono.txt')) {
        $licensePath = Join-Path $source "ui/src/fonts/$fontLicense"
        [void] $notices.AppendLine("=== Fontes da interface / $fontLicense ===").AppendLine([IO.File]::ReadAllText($licensePath))
    }
    $angularLicenses = Join-Path $source 'internal/workspaceweb/assets/site/3rdpartylicenses.txt'
    [void] $notices.AppendLine('=== Frontend Angular ===').AppendLine([IO.File]::ReadAllText($angularLicenses))
    [IO.File]::WriteAllText((Join-Path $staging 'LICENCAS-TERCEIROS.txt'), $notices.ToString())

    [IO.Directory]::Move($staging, $output)
    $size = (Get-ChildItem -LiteralPath $output -Recurse -File | Measure-Object Length -Sum).Sum
    Write-Output "Pacote Windows x64: $output ($size bytes)"
}
finally {
    Pop-Location
    foreach ($key in $oldTarget.Keys) {
        [Environment]::SetEnvironmentVariable($key, $oldTarget[$key], 'Process')
    }
    if (Test-Path -LiteralPath $staging) {
        $resolvedStaging = (Resolve-Path -LiteralPath $staging).ProviderPath
        $resolvedParent = (Resolve-Path -LiteralPath $parent).ProviderPath
        if ((Split-Path -Parent $resolvedStaging) -ieq $resolvedParent -and
            (Split-Path -Leaf $resolvedStaging) -match '^\.nexusvein-build-[0-9a-f]{32}$') {
            Remove-Item -LiteralPath $resolvedStaging -Recurse -Force
        }
    }
}
