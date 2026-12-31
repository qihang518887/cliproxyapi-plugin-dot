$ErrorActionPreference = 'Stop'
$dev = (Resolve-Path (Join-Path $PSScriptRoot '../dev')).Path
$tmp = New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ('dot-test-' + [guid]::NewGuid()))
$old = $env:DOT_TEST_DIR
try {
  $env:DOT_TEST_DIR = $tmp.FullName
  $overlay = Join-Path $tmp 'overlay.json'
  $map = @{}
  Copy-Item (Join-Path $PSScriptRoot 'testdata/fixtures') $tmp.FullName -Recurse
  $map[(Join-Path $PSScriptRoot 'endpoints.go')] = Join-Path $PSScriptRoot 'testdata/endpoints.go'

  $map[(Join-Path $dev 'test/dot_formats_test.go')] = Join-Path $PSScriptRoot 'testdata/formats_test.go'
  $map[(Join-Path $dev 'sdk/cliproxy/dot_dispatch_test.go')] = Join-Path $PSScriptRoot 'testdata/codex_dispatch_test.go'
  @{Replace=$map} | ConvertTo-Json | Set-Content -Encoding utf8NoBOM $overlay
  rtk "$env:GOROOT/bin/go.exe" -C $dev test -v -mod=readonly -overlay $overlay -count=1 -timeout 30s -run '^TestDotCodexDispatchBoundary$' ./sdk/cliproxy
  if ($LASTEXITCODE) { throw 'Codex dispatch probe failed' }
  rtk "$env:GOROOT/bin/go.exe" -C $PSScriptRoot build -mod=readonly -overlay $overlay -buildmode=c-shared -o (Join-Path $tmp 'codex-aeon.dll') .
  if ($LASTEXITCODE) { throw 'DLL build failed' }
  $binary = Join-Path $PSScriptRoot 'bin/codex-aeon.dll'
  if (Test-Path -LiteralPath $binary) {
    $binaryDir = New-Item -ItemType Directory -Path (Join-Path $tmp 'binary')
    Copy-Item -LiteralPath $binary -Destination $binaryDir.FullName
    $smoke = rtk "$env:GOROOT/bin/go.exe" -C $dev test -v -mod=readonly -overlay $overlay -count=1 -timeout 30s -run '^TestDotBinary$' ./test
    $smoke
    if ($LASTEXITCODE -or !($smoke -match 'PASS: TestDotBinary')) { throw 'Production DLL smoke test failed' }
  }
  $result = rtk "$env:GOROOT/bin/go.exe" -C $dev test -v -mod=readonly -overlay $overlay -count=1 -timeout 30s -run '^TestDotFormats$' ./test
  $result
  if ($LASTEXITCODE -or !($result -match 'PASS: TestDotFormats')) { throw 'Host regression missing or failed' }
} finally {
  $env:DOT_TEST_DIR = $old
  if ((Resolve-Path -LiteralPath $tmp.FullName).Path -eq $tmp.FullName) { Remove-Item -LiteralPath $tmp.FullName -Recurse -Force }
}
