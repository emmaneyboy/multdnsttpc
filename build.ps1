# multdnstt build script
# Usage:
#   powershell -ExecutionPolicy Bypass -File build.ps1                       # Debug build (engine + app)
#   powershell -ExecutionPolicy Bypass -File build.ps1 -Configuration Release
#   powershell -ExecutionPolicy Bypass -File build.ps1 -Package              # Release + single-file packages in dist\packages
param(
    [string]$Configuration = "Debug",
    [switch]$SkipEngine,
    [switch]$Package
)

$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$engineDir = Join-Path $root "engine"
$engineBin = Join-Path $engineDir "bin"
$engineExe = Join-Path $engineBin "multdnstt-engine.exe"
$appProj = Join-Path $root "src\MultDnstt.App\MultDnstt.App.csproj"

if (-not $SkipEngine) {
    Write-Host "==> Building Go sidecar (engine/cmd/multdnstt-engine)"
    Push-Location $engineDir
    try {
        New-Item -ItemType Directory -Force -Path $engineBin | Out-Null
        if (-not (Test-Path (Join-Path $engineDir "go.sum"))) { go mod tidy }
        go build -trimpath -ldflags "-s -w" -o $engineExe .\cmd\multdnstt-engine
        if ($LASTEXITCODE -ne 0) { throw "go build failed" }
    } finally {
        Pop-Location
    }
}

# wintun.dll is required for TUN mode (embedded into the app at build time).
$wintun = Join-Path $engineBin "wintun.dll"
if (-not (Test-Path $wintun)) {
    Write-Host "==> Downloading wintun.dll 0.14.1"
    $tmp = Join-Path $env:TEMP ("wintun-" + [Guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $tmp | Out-Null
    $zip = Join-Path $tmp "wintun.zip"
    Invoke-WebRequest -Uri "https://www.wintun.net/builds/wintun-0.14.1.zip" -OutFile $zip -UseBasicParsing
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [System.IO.Compression.ZipFile]::ExtractToDirectory($zip, $tmp)
    Copy-Item (Join-Path $tmp "wintun\bin\amd64\wintun.dll") $wintun -Force
    Copy-Item (Join-Path $tmp "wintun\LICENSE.txt") (Join-Path $engineBin "wintun-LICENSE.txt") -Force -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
Write-Host ("    sidecar: {0:N0} bytes, wintun.dll present: {1}" -f (Get-Item $engineExe).Length, (Test-Path $wintun))

if (-not $Package) {
    Write-Host "==> Building WPF client ($Configuration)"
    dotnet build $appProj -c $Configuration -nologo -v q
    if ($LASTEXITCODE -ne 0) { throw "dotnet build failed" }
    $outDir = Join-Path $root ("src\MultDnstt.App\bin\" + $Configuration + "\net10.0-windows")
    Write-Host "==> Done. Run: $outDir\multdnstt.exe"
    exit 0
}

# ---------------------------------------------------------------------------
# Single-file packages (same layout as the GitHub Actions workflow)
# ---------------------------------------------------------------------------
$csproj = Get-Content $appProj -Raw
$version = if ($csproj -match '<Version>([^<]+)</Version>') { $Matches[1] } else { "1.1.0" }
Write-Host "==> Publishing single-file packages for version $version"
$dist = Join-Path $root "dist"
$fwDir = Join-Path $dist "framework"
$scDir = Join-Path $dist "standalone"
$pkgDir = Join-Path $dist "packages"
foreach ($d in @($fwDir, $scDir, $pkgDir)) {
    if (Test-Path $d) { Remove-Item -Recurse -Force $d }
    New-Item -ItemType Directory -Force -Path $d | Out-Null
}

dotnet publish $appProj -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true -p:DebugType=embedded -p:Version=$version -o $fwDir -v q --nologo
if ($LASTEXITCODE -ne 0) { throw "framework-dependent publish failed" }
dotnet publish $appProj -c Release -r win-x64 --self-contained true -p:PublishSingleFile=true -p:DebugType=embedded -p:Version=$version -o $scDir -v q --nologo
if ($LASTEXITCODE -ne 0) { throw "standalone publish failed" }

Compress-Archive -Path (Join-Path $fwDir "*") -DestinationPath (Join-Path $pkgDir "multdnstt-$version-win-x64-framework-dependent.zip") -Force
Compress-Archive -Path (Join-Path $scDir "*") -DestinationPath (Join-Path $pkgDir "multdnstt-$version-win-x64-standalone.zip") -Force
Get-ChildItem $pkgDir | ForEach-Object { Write-Host ("    {0}  ({1:N0} bytes)" -f $_.Name, $_.Length) }
Write-Host "==> Done. Packages: $pkgDir"
