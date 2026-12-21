# release-dev.ps1 — 本地构建并发布 dev 分支的 Windows 测试 Release（pre-release）
#
# 用法（在仓库根目录、dev 分支上）：
#   powershell -ExecutionPolicy Bypass -File scripts\release-dev.ps1
#   powershell -ExecutionPolicy Bypass -File scripts\release-dev.ps1 -Tag dev-20261216-abc1234 -Notes "自定义说明"
#
# 产物：Windows x64/x86 zip（proxy + GUI + auth-test + wintun/WinDivert 模板资产）
#       + RELEASE_NOTES.md + SHA256SUMS，全部上传到 GitHub pre-release。
#
# 注意：需 GitHub token 于 %USERPROFILE%\Documents\token.txt（fine-grained PAT）。
#       资产上传用 --data-binary（-F multipart 会损坏文件，勿改）。

param(
    [string]$Tag = "",
    [string]$Notes = ""
)

$ErrorActionPreference = "Stop"
$repo = Split-Path -Parent $PSScriptRoot   # scripts/ 的父目录 = 仓库根
$tokenFile = Join-Path $HOME "Documents\token.txt"
$template = "C:\Users\Administrator\release-v111"
$outDir = Join-Path $env:TEMP ("release-dev-" + [DateTime]::Now.ToString("yyyyMMdd-HHmmss"))
$token = (Get-Content $tokenFile -Raw).Trim()
$env:Path = "C:\go126\bin;C:\Program Files\Git\cmd;$env:Path"

# --- 0. 前置检查 ---
if (-not (Test-Path $tokenFile)) { throw "token file not found: $tokenFile" }
if (-not (Test-Path $template)) { throw "template dir not found: $template (请先有 release-v111 模板)" }
$branch = (git -C $repo rev-parse --abbrev-ref HEAD).Trim()
if ($branch -ne "dev") { throw "must be on dev branch (current: $branch)" }
if (-not (Test-Path (Join-Path $repo "scripts"))) { New-Item -ItemType Directory -Path (Join-Path $repo "scripts") | Out-Null }

# --- 1. 生成 tag ---
$sha = (git -C $repo rev-parse --short HEAD).Trim()
if ([string]::IsNullOrWhiteSpace($Tag)) {
    $Tag = "dev-" + [DateTime]::Now.ToString("yyyyMMdd-HHmmss") + "-" + $sha
}
Write-Host "== tag: $Tag  (sha=$sha) =="

# --- 2. 构建 Go（proxy + auth-test，x64/x86）---
$proxy = Join-Path $repo "proxy"
$goBuildDir = Join-Path $proxy "build"
New-Item -ItemType Directory -Path $goBuildDir -Force | Out-Null
foreach ($t in @(@{a="amd64";s="x64"}, @{a="386";s="x86"})) {
    $env:GOOS = "windows"; $env:GOARCH = $t.a
    Remove-Item Env:GOARM -ErrorAction SilentlyContinue
    Write-Host "== build proxy $($t.s) =="
    & go -C $proxy build -o (Join-Path $goBuildDir "hotspot-proxy-win-$($t.s).exe") "./cmd/hotspot-proxy"
    if ($LASTEXITCODE -ne 0) { throw "go build proxy $($t.s) failed (exit $LASTEXITCODE)" }
    if (-not (Test-Path (Join-Path $goBuildDir "hotspot-proxy-win-$($t.s).exe"))) { throw "go build proxy $($t.s) reported success but no output file" }
    & go -C $proxy build -o (Join-Path $goBuildDir "hotspot-auth-test-win-$($t.s).exe") "./cmd/hotspot-auth-test"
    if ($LASTEXITCODE -ne 0) { throw "go build auth-test $($t.s) failed (exit $LASTEXITCODE)" }
    if (-not (Test-Path (Join-Path $goBuildDir "hotspot-auth-test-win-$($t.s).exe"))) { throw "go build auth-test $($t.s) reported success but no output file" }
}
Remove-Item Env:GOOS,Env:GOARCH -ErrorAction SilentlyContinue

# --- 3. 构建 C# GUI（x64/x86）---
$msbuild = "C:\BuildTools\MSBuild\Current\Bin\MSBuild.exe"
foreach ($p in @("x64","x86")) {
    Write-Host "== msbuild $p =="
    & $msbuild (Join-Path $repo "WifiHotspot.sln") "/p:Configuration=Release" "/p:Platform=$p" "/nologo" "/v:minimal" | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "msbuild $p failed" }
}

# --- 3b. 构建 WPF 预览（x64/x86）---
foreach ($p in @("x64","x86")) {
    Write-Host "== msbuild wpf $p =="
    & $msbuild (Join-Path $repo "WpfHotspot\WpfHotspot.csproj") "/p:Configuration=Release" "/p:Platform=$p" "/nologo" "/v:minimal" | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "msbuild wpf $p failed" }
}

# --- 4. 组装 staging（复制模板，覆盖新二进制）---
$archMap = @{
    "x64" = @{ go = "amd64"; dir = "x64" }
    "x86" = @{ go = "386";  dir = "x86" }
}
foreach ($arch in @("x64","x86")) {
    $m = $archMap[$arch]
    $stage = Join-Path $outDir $arch
    Copy-Item (Join-Path $template $m.dir) $stage -Recurse -Force
    # proxy / auth-test（Go 构建名与模板不同，复制后改名）
    Copy-Item (Join-Path $goBuildDir "hotspot-proxy-win-$arch.exe") (Join-Path $stage "hotspot-proxy.exe") -Force
    Copy-Item (Join-Path $goBuildDir "hotspot-auth-test-win-$arch.exe") (Join-Path $stage "hotspot-auth-test.exe") -Force
    # GUI（模板 x64/x86 bin 路径）
    Copy-Item (Join-Path $repo "WifiHotspot\bin\$arch\Release\WifiHotspot.exe") (Join-Path $stage "WifiHotspot.exe") -Force
    Copy-Item (Join-Path $repo "WifiHotspot\bin\$arch\Release\WifiHotspot.exe.config") (Join-Path $stage "WifiHotspot.exe.config") -Force
    # WPF 预览（附加 exe + MaterialDesign 依赖 dll）
    Copy-Item (Join-Path $repo "WpfHotspot\bin\$arch\Release\WpfHotspot.exe") (Join-Path $stage "WpfHotspot.exe") -Force
    Copy-Item (Join-Path $repo "WpfHotspot\bin\$arch\Release\MaterialDesignThemes.Wpf.dll") (Join-Path $stage "MaterialDesignThemes.Wpf.dll") -Force
    Copy-Item (Join-Path $repo "WpfHotspot\bin\$arch\Release\MaterialDesignColors.dll") (Join-Path $stage "MaterialDesignColors.dll") -Force
    Copy-Item (Join-Path $repo "WpfHotspot\bin\$arch\Release\Microsoft.Xaml.Behaviors.dll") (Join-Path $stage "Microsoft.Xaml.Behaviors.dll") -Force
    # 实际版本号（GUI「关于」页显示真实 tag，而非程序集 1.1.2）
    Set-Content -Path (Join-Path $stage "version.txt") -Value $Tag -Encoding ASCII
    Write-Host "== staged $arch =="
}

# --- 5. 打 zip + SHA256SUMS ---
$files = @()
foreach ($arch in @("x64","x86")) {
    $zip = Join-Path $outDir "OneNetShare-windows-$arch-$Tag.zip"
    Compress-Archive -Path (Join-Path $outDir $arch) -DestinationPath $zip -CompressionLevel Optimal
    $files += $zip
    Write-Host "== zipped $arch =="
}
# RELEASE_NOTES
$notesPath = Join-Path $outDir "RELEASE_NOTES.md"
$defaultNotes = @"
# $Tag（dev 测试构建）

- 分支：dev（$sha），Windows x86/x64 测试包（proxy + GUI + auth-test + wintun/WinDivert）。
- 用途：**校园网自动认证 / 代理功能实测**，非稳定发布。
- 变更：见 [HANDOVER](docs/HANDOVER.md) B.7.x 与本仓库提交历史。
- **WPF 预览**：包内含 `WpfHotspot.exe`（MaterialDesign 深色冷青主题骨架，非正式 GUI）。运行查看效果，确认后再迁移功能；正式功能仍用 `WifiHotspot.exe`。
"@
if ([string]::IsNullOrWhiteSpace($Notes)) { $Notes = $defaultNotes }
Set-Content -Path $notesPath -Value $Notes -Encoding UTF8
$files += $notesPath
# SHA256SUMS（zip + notes）
$shaFile = Join-Path $outDir "SHA256SUMS"
$lines = @()
foreach ($f in $files) {
    $h = (Get-FileHash $f -Algorithm SHA256).Hash.ToLower()
    $lines += "$h  $(Split-Path $f -Leaf)"
}
Set-Content -Path $shaFile -Value $lines -Encoding Ascii
$files += $shaFile
Write-Host "== assets ready =="

# --- 6. git tag + push ---
Write-Host "== tagging =="
git -C $repo tag -a $Tag -m "dev test build $Tag ($sha)" | Out-Host
if ($LASTEXITCODE -ne 0) { Write-Warning "tag $Tag may already exist; continuing" }
$b64 = [Convert]::ToBase64String([Text.Encoding]::ASCII.GetBytes("x-access-token:$token"))
git -C $repo -c "http.extraheader=AUTHORIZATION: Basic $b64" push origin $Tag | Out-Host
if ($LASTEXITCODE -ne 0) { throw "git push tag failed" }

# --- 7. 创建 GitHub pre-release + 上传资产 ---
Write-Host "== creating release =="
$body = @{
    tag_name = $Tag
    name = $Tag
    body = $Notes
    prerelease = $true
} | ConvertTo-Json
$bodyFile = Join-Path $outDir "release-body.json"
[IO.File]::WriteAllText($bodyFile, $body, (New-Object Text.UTF8Encoding($false)))
$relRaw = curl.exe -sS -X POST "https://api.github.com/repos/cyqmq/OneNetShare/releases" `
    -H "Authorization: Bearer $token" -H "Accept: application/vnd.github+json" `
    -H "User-Agent: OneNetShare-release" -H "Content-Type: application/json" `
    --data-binary "@$bodyFile"
if ($LASTEXITCODE -ne 0) { throw "release create curl failed: $relRaw" }
$relId = 0
if ($relRaw -match '"id":\s*(\d+)') { $relId = [int]$Matches[1] }
if ($relId -eq 0) {
    # tag 已存在 release（重跑）：获取现有 release
    Write-Host "  release create returned existing/error, fetching by tag..."
    $existRaw = curl.exe -sS "https://api.github.com/repos/cyqmq/OneNetShare/releases/tags/$Tag" `
        -H "Authorization: Bearer $token" -H "Accept: application/vnd.github+json" `
        -H "User-Agent: OneNetShare-release"
    if ($existRaw -match '"id":\s*(\d+)') { $relId = [int]$Matches[1] }
}
if ($relId -eq 0) { throw "release create failed: $relRaw" }
Write-Host "== release id=$relId =="

$base = "https://uploads.github.com/repos/cyqmq/OneNetShare/releases/$relId/assets"
foreach ($f in $files) {
    $name = Split-Path $f -Leaf
    $ct = if ($name -like "*.zip") { "application/zip" } elseif ($name -like "*.md") { "text/markdown" } else { "text/plain" }
    Write-Host "== upload $name =="
    $resp = curl.exe -sS -X POST "$base`?name=$name" `
        -H "Authorization: Bearer $token" -H "Accept: application/vnd.github+json" `
        -H "User-Agent: OneNetShare-release" -H "Content-Type: $ct" `
        --data-binary "@$f"
    if ($LASTEXITCODE -ne 0 -or -not $resp) { throw "upload $name failed" }
    if ($resp -notmatch '"id":\s*(\d+)') { throw "upload $name rejected: $resp" }
    Write-Host "  OK id=$($Matches[1])"
}

Write-Host ""
Write-Host "=== DONE ==="
Write-Host "Release: https://github.com/cyqmq/OneNetShare/releases/tag/$Tag"
Write-Host "Artifacts:"
$files | ForEach-Object { Write-Host "  $(Split-Path $_ -Leaf)  $((Get-Item $_).Length) bytes" }
