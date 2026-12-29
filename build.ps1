$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    New-Item -ItemType Directory -Force -Path 'build\windows', 'dist' | Out-Null
    Copy-Item 'appicon.png' 'build\appicon.png' -Force
    Copy-Item 'localsnap.ico' 'build\windows\icon.ico' -Force

    # Wails v2.16.0: static frontend, no generated bindings or module updates.
    wails build -platform windows/amd64 -skipbindings -s -m -nosyncgomod
    if ($LASTEXITCODE) { exit $LASTEXITCODE }

    Copy-Item 'build\bin\LocalSnap.exe' 'dist\LocalSnap.exe' -Force
} finally {
    Pop-Location
}
