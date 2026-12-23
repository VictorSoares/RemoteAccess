param(
    [switch]$SkipCrossBuild = $false
)

$ErrorActionPreference = "Stop"
$env:Path = "C:\Program Files\Go\bin;$env:USERPROFILE\go\bin;" + $env:Path

Write-Host "=== [1/4] Verificando invariantes do winres.json ===" -ForegroundColor Cyan
$winres = Get-Content "winres/winres.json" -Raw | ConvertFrom-Json
if (-not $winres.RT_GROUP_ICON."#1") {
    throw "ERRO: winres/winres.json deve manter RT_GROUP_ICON '#1' (nunca renomear)."
}
if ($winres.RT_GROUP_ICON."#1"."0000"[0] -ne "icon.png") {
    throw "ERRO: o primeiro icone da lista 0000 em winres/winres.json deve ser 'icon.png' (256px)."
}
Write-Host "OK: RT_GROUP_ICON #1 e ordem 256px->16px preservados." -ForegroundColor Green

Write-Host "=== [2/4] Rodando suite completa de testes Go (sem cache) ===" -ForegroundColor Cyan
go test -count=1 ./internal/... ./cmd/...
if ($LASTEXITCODE -ne 0) { throw "Falha nos testes Go." }

Write-Host "=== [3/5] Validando sintaxe JS (dashboard.html e app.js) ===" -ForegroundColor Cyan
node -e "const fs=require('fs'),vm=require('vm'); const html=fs.readFileSync('internal/signaling/web/dashboard.html','utf8'); [...html.matchAll(/<script[^>]*>([\s\S]*?)<\/script>/gi)].forEach((m,i)=>new vm.Script(m[1],{filename:'dash_'+i+'.js'})); new vm.Script(fs.readFileSync('internal/server/web/app.js','utf8'),{filename:'app.js'}); console.log('JS_SYNTAX_OK');"
if ($LASTEXITCODE -ne 0) { throw "Falha na validacao de sintaxe JS." }

Write-Host "=== [4/5] Validando layout e dock do dashboard (Playwright 1920/1366/1280) ===" -ForegroundColor Cyan
if (Test-Path "node_modules/playwright") {
    node scripts/test_dashboard_layout.mjs
    if ($LASTEXITCODE -ne 0) { throw "Falha no teste de layout/dock do dashboard." }
} else {
    Write-Host "AVISO: Playwright nao instalado em node_modules; pulando teste visual." -ForegroundColor Yellow
}

if (-not $SkipCrossBuild) {
    Write-Host "=== [5/5] Validando cross-compile (linux/amd64 e windows/amd64) ===" -ForegroundColor Cyan
    $prevCgo = $env:CGO_ENABLED
    $prevOs = $env:GOOS
    $prevArch = $env:GOARCH
    try {
        $env:CGO_ENABLED = "0"
        $env:GOOS = "linux"
        $env:GOARCH = "amd64"
        go build -ldflags="-s -w" -o "$env:TEMP\ra-check-signaling" ./cmd/signaling
        if ($LASTEXITCODE -ne 0) { throw "Falha no build linux signaling." }
        go build -trimpath -ldflags="-s -w" -o "$env:TEMP\ra-check-linux" ./cmd/remoteaccess
        if ($LASTEXITCODE -ne 0) { throw "Falha no build linux remoteaccess." }

        $env:GOOS = "windows"
        $env:GOARCH = "amd64"
        go build -trimpath -ldflags="-H=windowsgui -s -w" -o "$env:TEMP\ra-check-win.exe" ./cmd/remoteaccess
        if ($LASTEXITCODE -ne 0) { throw "Falha no build windows remoteaccess." }
        Write-Host "OK: Todos os binarios compilaram sem erros." -ForegroundColor Green
    } finally {
        $env:CGO_ENABLED = $prevCgo
        $env:GOOS = $prevOs
        $env:GOARCH = $prevArch
    }
}

Write-Host "=== CHECKLIST PRE-COMMIT CONCLUIDO COM SUCESSO ===" -ForegroundColor Green
