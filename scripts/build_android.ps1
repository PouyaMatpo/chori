param(
    [switch]$Test,
    [switch]$NoLaunch,
    [string]$Device
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$CoreDir = Join-Path $Root "core"
$AppDir = Join-Path $Root "app"
$LibsDir = Join-Path $AppDir "android\app\libs"
$ApkPath = Join-Path $AppDir "build\app\outputs\flutter-apk\app-release.apk"
$PackageId = "dev.choriconnect.chori_connect"
$MainActivity = "$PackageId/.MainActivity"
$RequiredNdkVersion = "28.2.13676358"
$RequiredPlatform = "android-36"

if (-not (Get-Command flutter -ErrorAction SilentlyContinue) -and (Test-Path "C:\src\flutter\bin\flutter.bat")) {
    $env:PATH = "C:\src\flutter\bin;$env:PATH"
}

function Resolve-AndroidSdk {
    $candidates = @()
    if ($env:ANDROID_HOME) { $candidates += $env:ANDROID_HOME }
    if ($env:ANDROID_SDK_ROOT) { $candidates += $env:ANDROID_SDK_ROOT }
    $localProps = Join-Path $AppDir "android\local.properties"
    if (Test-Path $localProps) {
        foreach ($line in Get-Content $localProps) {
            if ($line -match '^sdk\.dir=(.+)$') {
                $p = $Matches[1].Trim() -replace '\\\\', '\' -replace '\\:', ':'
                $candidates += $p
            }
        }
    }
    $candidates += @("C:\Android\Sdk", (Join-Path $env:LOCALAPPDATA "Android\Sdk"))

    foreach ($c in $candidates) {
        if ($c -and (Test-Path $c)) {
            return (Resolve-Path $c).Path
        }
    }
    throw "Could not locate Android SDK. Set ANDROID_HOME or install it to C:\Android\Sdk."
}

function Test-TcpPort {
    param([string]$HostName, [int]$Port)
    $client = New-Object System.Net.Sockets.TcpClient
    try {
        $iar = $client.BeginConnect($HostName, $Port, $null, $null)
        if (-not $iar.AsyncWaitHandle.WaitOne(250, $false)) {
            return $false
        }
        $client.EndConnect($iar)
        return $true
    } catch {
        return $false
    } finally {
        $client.Dispose()
    }
}

function Ensure-AndroidBuildToolchain {
    param([string]$SdkDir)

    $missing = @()
    if (-not (Test-Path (Join-Path $SdkDir "platforms\$RequiredPlatform"))) {
        $missing += "platforms;$RequiredPlatform"
    }
    $buildToolsDir = Join-Path $SdkDir "build-tools"
    $hasBuildTools = (Test-Path $buildToolsDir) -and ((Get-ChildItem $buildToolsDir -Directory -ErrorAction SilentlyContinue | Measure-Object).Count -gt 0)
    if (-not $hasBuildTools) {
        $missing += "build-tools;36.0.0"
    }
    $ndkDir = Join-Path $SdkDir "ndk\$RequiredNdkVersion"
    if (-not (Test-Path $ndkDir)) {
        $missing += "ndk;$RequiredNdkVersion"
    }

    if ($missing.Count -gt 0) {
        $androidCli = Join-Path $SdkDir "cmdline-tools\latest\bin\android.exe"
        $sdkManager = Join-Path $SdkDir "cmdline-tools\latest\bin\sdkmanager.bat"
        if (-not (Test-Path $androidCli) -and -not (Test-Path $sdkManager)) {
            throw "Missing Android SDK components ($($missing -join ', ')) and no cmdline-tools installer was found in $SdkDir."
        }

        Write-Host "==> Installing missing Android SDK packages: $($missing -join ', ')..."
        $prevHttp = $env:HTTP_PROXY
        $prevHttps = $env:HTTPS_PROXY
        if (-not $env:HTTPS_PROXY -and -not $env:HTTP_PROXY) {
            $inet = Get-ItemProperty "HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings" -ErrorAction SilentlyContinue
            if ($inet -and $inet.ProxyEnable -eq 1 -and $inet.ProxyServer) {
                $proxyUrl = if ($inet.ProxyServer -match '^https?://') { $inet.ProxyServer } else { "http://$($inet.ProxyServer)" }
                $env:HTTP_PROXY = $proxyUrl
                $env:HTTPS_PROXY = $proxyUrl
            } elseif (Test-TcpPort -HostName "127.0.0.1" -Port 2020) {
                $env:HTTP_PROXY = "http://127.0.0.1:2020"
                $env:HTTPS_PROXY = "http://127.0.0.1:2020"
            }
        }
        try {
            if (Test-Path $androidCli) {
                & $androidCli --sdk="$SdkDir" sdk install @missing | Out-Host
            } else {
                ("y`n" * 10) | & $sdkManager "--sdk_root=$SdkDir" @missing | Out-Host
            }
            if ($LASTEXITCODE -ne 0) {
                throw "Android SDK component installation failed (exit code $LASTEXITCODE). Connect chori/VPN if dl.google.com is unreachable and re-run .\scripts\build_android.ps1."
            }
        } finally {
            $env:HTTP_PROXY = $prevHttp
            $env:HTTPS_PROXY = $prevHttps
        }
    }

    if (-not (Test-Path $ndkDir)) {
        $fallbackNdk = Get-ChildItem (Join-Path $SdkDir "ndk") -Directory -ErrorAction SilentlyContinue | Sort-Object Name | Select-Object -Last 1
        if ($fallbackNdk) {
            $ndkDir = $fallbackNdk.FullName
        } else {
            throw "Android NDK not found in $SdkDir\ndk."
        }
    }
    return $ndkDir
}

function Resolve-AdbPath {
    param([string]$SdkDir)
    $sdkAdb = Join-Path $SdkDir "platform-tools\adb.exe"
    if (Test-Path $sdkAdb) { return $sdkAdb }
    $cmd = Get-Command adb -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    throw "Could not locate adb.exe in $SdkDir\platform-tools or PATH."
}

function Resolve-TargetAndroidDevice {
    param(
        [string]$Adb,
        [string]$RequestedDevice
    )

    $lines = & $Adb devices 2>&1
    if ($LASTEXITCODE -ne 0) {
        throw "adb devices failed: $lines"
    }

    $connected = @()
    $unauthorized = @()
    foreach ($line in $lines) {
        if ($line -match '^(\S+)\s+(device|offline|unauthorized|authorizing)\b') {
            $serial = $Matches[1]
            $state = $Matches[2]
            if ($state -eq 'device') {
                $connected += $serial
            } else {
                $unauthorized += "$serial ($state)"
            }
        }
    }

    if ($RequestedDevice) {
        if ($connected -contains $RequestedDevice) {
            return $RequestedDevice
        }
        throw "Requested Android device '$RequestedDevice' is not ready. Ready: $($connected -join ', '); Other: $($unauthorized -join ', ')."
    }

    if ($connected.Count -eq 1) {
        return $connected[0]
    }
    if ($connected.Count -gt 1) {
        $emulators = @($connected | Where-Object { $_ -like 'emulator-*' })
        if ($emulators.Count -eq 1) {
            return $emulators[0]
        }
        throw "Multiple Android devices connected ($($connected -join ', ')). Pass -Device <serial>."
    }
    if ($unauthorized.Count -gt 0) {
        throw "Android device(s) not ready: $($unauthorized -join ', '). Wait for emulator boot or authorize USB debugging."
    }
    throw "No Android emulator or device connected. Start the Android emulator and re-run .\scripts\build_android.ps1."
}

function Get-InstalledVersionCode {
    param(
        [string]$Adb,
        [string]$Serial,
        [string]$Pkg
    )
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $out = & $Adb -s $Serial shell dumpsys package $Pkg 2>$null | Out-String
        if ($out -match 'versionCode=(\d+)') {
            return [int]$Matches[1]
        }
    } catch {} finally {
        $ErrorActionPreference = $prev
    }
    return 0
}

$AndroidHome = Resolve-AndroidSdk
$env:ANDROID_HOME = $AndroidHome
$env:ANDROID_SDK_ROOT = $AndroidHome
$NdkDir = Ensure-AndroidBuildToolchain -SdkDir $AndroidHome
$env:ANDROID_NDK_HOME = $NdkDir
$AdbExe = Resolve-AdbPath -SdkDir $AndroidHome

New-Item -ItemType Directory -Force -Path $LibsDir | Out-Null

Write-Host "==> Building gomobile AAR (chori_core.aar) for Android..."
Push-Location $CoreDir
$env:GOTOOLCHAIN = "go1.26.11"
$ToolsDir = Join-Path $CoreDir "build\tools"
New-Item -ItemType Directory -Force -Path $ToolsDir | Out-Null
$prevGoBin = $env:GOBIN
$env:GOBIN = $ToolsDir
try {
    go install golang.org/x/mobile/cmd/gobind golang.org/x/mobile/cmd/gomobile
    if ($LASTEXITCODE -ne 0) { throw "go install gobind/gomobile failed with exit code $LASTEXITCODE" }
} finally {
    $env:GOBIN = $prevGoBin
}
$env:PATH = "$ToolsDir;$env:PATH"

$BuildDir = Join-Path $CoreDir "build"
New-Item -ItemType Directory -Force -Path $BuildDir | Out-Null
go mod download golang.org/x/sys
if ($LASTEXITCODE -ne 0) { Pop-Location; throw "go mod download golang.org/x/sys failed" }
$XsysDir = (& go list -m -f '{{.Dir}}' golang.org/x/sys).Trim()
$XsysBuild = Join-Path $BuildDir "xsys"
if (Test-Path $XsysBuild) { Remove-Item -Recurse -Force $XsysBuild }
Copy-Item -Recurse -Force $XsysDir $XsysBuild
Get-ChildItem -Recurse $XsysBuild | ForEach-Object {
    if ($_.Attributes -band [IO.FileAttributes]::ReadOnly) {
        $_.Attributes = $_.Attributes -bxor [IO.FileAttributes]::ReadOnly
    }
}
Copy-Item -Force (Join-Path $CoreDir "mobile\overlay\cpu_linux_arm64.go.src") (Join-Path $XsysBuild "cpu\cpu_linux_arm64.go")

$GoModBackup = Join-Path $BuildDir "go.mod.android.bak"
$GoSumBackup = Join-Path $BuildDir "go.sum.android.bak"
Copy-Item -Force (Join-Path $CoreDir "go.mod") $GoModBackup
Copy-Item -Force (Join-Path $CoreDir "go.sum") $GoSumBackup

try {
    go mod edit -replace="golang.org/x/sys=./build/xsys"
    if ($LASTEXITCODE -ne 0) { throw "go mod edit failed" }
    gomobile bind "-target=android/arm64,android/arm" -androidapi 24 -trimpath "-ldflags=-s -w" -o "$LibsDir\chori_core.aar" ./mobile
    if ($LASTEXITCODE -ne 0) { throw "gomobile bind failed with exit code $LASTEXITCODE" }
} finally {
    if (Test-Path $GoModBackup) { Move-Item -Force $GoModBackup (Join-Path $CoreDir "go.mod") }
    if (Test-Path $GoSumBackup) { Move-Item -Force $GoSumBackup (Join-Path $CoreDir "go.sum") }
    if (Test-Path $XsysBuild) { Remove-Item -Recurse -Force $XsysBuild -ErrorAction SilentlyContinue }
    Pop-Location
}

$KeyPropsPath = Join-Path $AppDir "android\key.properties"
$CreatedKeyProps = $false
$KeystorePath = Join-Path $Root "private\android-signing\release.jks"
$PassPath = Join-Path $Root "private\android-signing\password.txt"
if ((-not (Test-Path $KeyPropsPath)) -and (Test-Path $KeystorePath) -and (Test-Path $PassPath)) {
    $storePass = (Get-Content $PassPath -Raw).Trim()
    $storeFileEscaped = $KeystorePath -replace '\\', '/'
    [IO.File]::WriteAllText(
        $KeyPropsPath,
        "storeFile=$storeFileEscaped`nstorePassword=$storePass`nkeyAlias=chori`nkeyPassword=$storePass`n"
    )
    $CreatedKeyProps = $true
}

$Serial = Resolve-TargetAndroidDevice -Adb $AdbExe -RequestedDevice $Device
$InstalledVersionCode = Get-InstalledVersionCode -Adb $AdbExe -Serial $Serial -Pkg $PackageId
$BuildNumber = if ($InstalledVersionCode -gt 0) { $InstalledVersionCode + 1 } else { 1 }

try {
    Write-Host "==> Building Flutter Android APK (versionCode $BuildNumber)..."
    Push-Location $AppDir
    try {
        flutter pub get
        if ($LASTEXITCODE -ne 0) { throw "flutter pub get failed" }

        $flutterArgs = @(
            "build", "apk", "--release",
            "--target-platform", "android-arm64,android-arm",
            "--build-number", "$BuildNumber",
            "--dart-define=CHORI_DEV=true"
        )
        $BuildJson = Join-Path $Root "private\build.json"
        if (Test-Path $BuildJson) {
            $flutterArgs += "--dart-define-from-file=$BuildJson"
        }
        & flutter @flutterArgs
        if ($LASTEXITCODE -ne 0) { throw "flutter build apk failed" }
    } finally {
        Pop-Location
    }
} finally {
    if ($CreatedKeyProps -and (Test-Path $KeyPropsPath)) {
        Remove-Item -Force $KeyPropsPath -ErrorAction SilentlyContinue
    }
}

if ($Test) {
    Write-Host "==> Running Go tests..."
    Push-Location $CoreDir
    try {
        go test ./...
        if ($LASTEXITCODE -ne 0) { throw "Go tests failed with exit code $LASTEXITCODE" }
    } finally {
        Pop-Location
    }

    Write-Host "==> Running Flutter tests..."
    Push-Location $AppDir
    try {
        flutter test
        if ($LASTEXITCODE -ne 0) { throw "Flutter tests failed with exit code $LASTEXITCODE" }
    } finally {
        Pop-Location
    }
}

Write-Host "==> Updating $PackageId on Android target $Serial..."
& $AdbExe -s $Serial wait-for-device | Out-Null

$bootDeadline = (Get-Date).AddSeconds(45)
while ((Get-Date) -lt $bootDeadline) {
    $booted = (& $AdbExe -s $Serial shell getprop sys.boot_completed 2>$null | Out-String).Trim()
    if ($booted -eq "1") { break }
    Start-Sleep -Milliseconds 500
}

& $AdbExe -s $Serial shell am force-stop $PackageId | Out-Null

$prevEap = $ErrorActionPreference
$ErrorActionPreference = "Continue"
try {
    $installOut = & $AdbExe -s $Serial install -r -d $ApkPath 2>&1 | Out-String
    $installExit = $LASTEXITCODE
    if ($installExit -ne 0) {
        if ($installOut -match "INSTALL_FAILED_UPDATE_INCOMPATIBLE|INSTALL_FAILED_VERSION_DOWNGRADE") {
            Write-Warning "Existing installation could not be upgraded in-place; uninstalling and reinstalling..."
            & $AdbExe -s $Serial uninstall $PackageId | Out-Null
            $installOut = & $AdbExe -s $Serial install -d $ApkPath 2>&1 | Out-String
            $installExit = $LASTEXITCODE
            if ($installExit -ne 0) {
                throw "adb install failed: $installOut"
            }
        } else {
            throw "adb install failed: $installOut"
        }
    }
} finally {
    $ErrorActionPreference = $prevEap
}

Write-Host "==> Done (Android release APK): $ApkPath"

if (-not $NoLaunch) {
    Write-Host "==> Opening new version on $Serial..."
    $startOut = & $AdbExe -s $Serial shell am start -W -n $MainActivity 2>&1 | Out-String
    if ($LASTEXITCODE -ne 0) {
        throw "Failed to launch $MainActivity on ${Serial}: $startOut"
    }
    Start-Sleep -Milliseconds 1500
    $appPid = (& $AdbExe -s $Serial shell pidof $PackageId 2>$null | Out-String).Trim()
    if (-not $appPid) {
        throw "Launched $MainActivity on $Serial, but $PackageId exited immediately."
    }
    Write-Host "==> Running on $Serial (PID $appPid)"
}
