$ErrorActionPreference = 'Stop'
Push-Location $PSScriptRoot
try {
    $python = '.\.venv\Scripts\python.exe'
    if (-not (Test-Path $python)) {
        python -m venv .venv
        if ($LASTEXITCODE) { exit $LASTEXITCODE }
    }

    & $python -m pip install -r requirements.txt
    if ($LASTEXITCODE) { exit $LASTEXITCODE }

    & $python -m PyInstaller --onefile --windowed --name LocalSnap --icon localsnap.ico --add-data 'localsnap.ico;.' main.py
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
} finally {
    Pop-Location
}
