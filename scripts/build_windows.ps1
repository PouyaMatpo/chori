param(
    [switch]$Test,
    [switch]$NoLaunch,
    [switch]$SwapOnly
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$CoreDir = Join-Path $Root "core"
$AppDir = Join-Path $Root "app"
$OutDir = Join-Path $AppDir "build\windows\x64\runner\Release"

if (-not $SwapOnly) {
    if (-not (Get-Command flutter -ErrorAction SilentlyContinue) -and (Test-Path "C:\src\flutter\bin\flutter.bat")) {
        $env:PATH = "C:\src\flutter\bin;$env:PATH"
    }

    Write-Host "==> Building Go core service (chori-core.exe)..."
    Push-Location $CoreDir
    $env:GOTOOLCHAIN = "go1.26.11"
    $env:CGO_ENABLED = "0"
    go build -ldflags="-s -w -H=windowsgui" -o "build\chori-core.exe" ./cmd/chori-core
    if ($LASTEXITCODE -ne 0) { throw "Go build failed with exit code $LASTEXITCODE" }
    Pop-Location

    $WinBuildDir = Join-Path $AppDir "build\windows"
    $CacheFile = Join-Path $WinBuildDir "x64\CMakeCache.txt"
    if (Test-Path $CacheFile) {
        $cache = Get-Content $CacheFile -Raw
        if ($cache -match "CMAKE_PROJECT_NAME:STATIC=chori_connect") {
            Remove-Item -Recurse -Force $WinBuildDir
        }
    }

    Write-Host "==> Building Flutter Windows release (chori.exe)..."
    $RcFile = Join-Path $AppDir "windows\runner\Runner.rc"
    $IcoFile = Join-Path $AppDir "windows\runner\resources\app_icon.ico"
    if ((Test-Path $RcFile) -and (Test-Path $IcoFile) -and ((Get-Item $IcoFile).LastWriteTime -gt (Get-Item $RcFile).LastWriteTime)) {
        (Get-Item $RcFile).LastWriteTime = Get-Date
    }
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue (Join-Path $AppDir "build\flutter_assets")
    Remove-Item -Recurse -Force -ErrorAction SilentlyContinue (Join-Path $OutDir "data\flutter_assets")
    Push-Location $AppDir
    flutter pub get
    if ($LASTEXITCODE -ne 0) { throw "flutter pub get failed" }
    flutter build windows --release --no-tree-shake-icons "--dart-define-from-file=$Root\private\build.json" --dart-define=CHORI_DEV=true
    if ($LASTEXITCODE -ne 0) { throw "flutter build windows failed" }
    Pop-Location

    # Remove legacy single-process DLL, wintun.dll (replaced by NDISAPI), or renamed executables if present
    Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $OutDir "chori_core.dll")
    Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $OutDir "chori_connect.exe")
    Remove-Item -Force -ErrorAction SilentlyContinue (Join-Path $OutDir "wintun.dll")

    Copy-Item -Force (Join-Path $CoreDir "build\chori-core.exe") (Join-Path $OutDir "chori-core.exe")
    Copy-Item -Recurse -Force (Join-Path $CoreDir "driver") $OutDir
}

$BinDir = Join-Path $Root "bin"
$FinalExe = Join-Path $BinDir "chori.exe"

if ((-not $SwapOnly) -and $Test) {
    Write-Host "==> Running Go tests..."
    Push-Location $CoreDir
    go test ./...
    if ($LASTEXITCODE -ne 0) { Pop-Location; throw "Go tests failed with exit code $LASTEXITCODE" }
    Pop-Location

    Write-Host "==> Running Flutter tests..."
    Push-Location $AppDir
    flutter test
    if ($LASTEXITCODE -ne 0) { Pop-Location; throw "Flutter tests failed with exit code $LASTEXITCODE" }
    Pop-Location
}

function Test-IsAdministrator {
    $identity = [System.Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object System.Security.Principal.WindowsPrincipal($identity)
    return $principal.IsInRole([System.Security.Principal.WindowsBuiltInRole]::Administrator)
}

function Stop-ChoriProcesses {
    param(
        [string[]]$Names,
        [int]$TimeoutSeconds = 10
    )

    $running = @(Get-Process -Name $Names -ErrorAction SilentlyContinue)
    if ($running.Count -eq 0) {
        return
    }

    Write-Host "==> Closing currently running chori process(es)..."
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    $accessDenied = $false

    while ($true) {
        $remaining = @(Get-Process -Name $Names -ErrorAction SilentlyContinue)
        if ($remaining.Count -eq 0) {
            return
        }

        foreach ($proc in $remaining) {
            try {
                Stop-Process -Id $proc.Id -Force -ErrorAction Stop
            } catch {
                if ($_.CategoryInfo.Category -eq [System.Management.Automation.ErrorCategory]::PermissionDenied -or
                    $_.Exception.Message -match "Access is denied") {
                    $accessDenied = $true
                }
            }
        }

        if ((Get-Date) -ge $deadline) {
            break
        }
        Start-Sleep -Milliseconds 150
    }

    $stillRunning = @(Get-Process -Name $Names -ErrorAction SilentlyContinue)
    if ($stillRunning.Count -gt 0) {
        $desc = ($stillRunning | ForEach-Object { "$($_.ProcessName) (PID $($_.Id))" }) -join ", "
        if ($accessDenied) {
            throw "Could not close running process(es): $desc (access denied - chori may be running elevated as Administrator). Close chori manually or run this script as Administrator. Existing bin\ was left intact."
        }
        throw "Timed out waiting for running process(es) to exit: $desc. Existing bin\ was left intact."
    }
}

function Move-BinContentsWithRollback {
    param(
        [string]$BinDir,
        [string]$BackupDir,
        [string]$StagingDir,
        [string[]]$ProcNames,
        [int]$TimeoutSeconds = 8
    )

    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    $lastError = $null

    while ($true) {
        Stop-ChoriProcesses -Names $ProcNames -TimeoutSeconds 5
        $movedItems = @()
        $installedItems = @()
        try {
            if (-not (Test-Path $BackupDir)) {
                New-Item -ItemType Directory -Force -Path $BackupDir | Out-Null
            }
            # Move executables/DLLs first so any file lock fails before touching data\
            $items = @(Get-ChildItem -Path $BinDir -Force | Sort-Object @{ Expression = { $_.PSIsContainer } }, Name)
            foreach ($item in $items) {
                $dest = Join-Path $BackupDir $item.Name
                Move-Item -Path $item.FullName -Destination $dest -Force -ErrorAction Stop
                $movedItems += [pscustomobject]@{ Source = $item.FullName; Backup = $dest }
            }
            foreach ($staged in (Get-ChildItem -Path $StagingDir -Force)) {
                $target = Join-Path $BinDir $staged.Name
                Move-Item -Path $staged.FullName -Destination $target -Force -ErrorAction Stop
                $installedItems += $target
            }
            Remove-Item -Path $StagingDir -Recurse -Force -ErrorAction SilentlyContinue
            return
        } catch {
            $lastError = $_
            foreach ($installed in $installedItems) {
                if (Test-Path $installed) {
                    Remove-Item -Path $installed -Recurse -Force -ErrorAction SilentlyContinue
                }
            }
            for ($i = $movedItems.Count - 1; $i -ge 0; $i--) {
                $entry = $movedItems[$i]
                if ((Test-Path $entry.Backup) -and -not (Test-Path $entry.Source)) {
                    Move-Item -Path $entry.Backup -Destination $entry.Source -Force -ErrorAction SilentlyContinue
                }
            }
            if ((Get-Date) -ge $deadline) {
                throw $lastError
            }
            Start-Sleep -Milliseconds 250
        }
    }
}

function Start-ChoriDesktopApp {
    param(
        [string]$ExePath,
        [string]$WorkingDirectory
    )

    $waitAndVerifyAlive = {
        param([int]$TimeoutSeconds)
        $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
        $seen = $false
        while ((Get-Date) -lt $deadline) {
            if (Get-Process -Name "chori" -ErrorAction SilentlyContinue) {
                $seen = $true
                break
            }
            Start-Sleep -Milliseconds 150
        }
        if (-not $seen) {
            return $false
        }
        Start-Sleep -Milliseconds 1200
        return [bool](Get-Process -Name "chori" -ErrorAction SilentlyContinue)
    }

    # Prefer Windows Explorer shell launch so the GUI runs detached from this
    # script's console/job object in the user's normal desktop session.
    try {
        Start-Process -FilePath "explorer.exe" -ArgumentList "`"$ExePath`""
        if (& $waitAndVerifyAlive 6) {
            return
        }
    } catch {
        Write-Warning "Explorer launch failed ($($_.Exception.Message)); trying Scheduled Task..."
    }

    $taskName = "LaunchChoriConnect"
    try {
        $action = New-ScheduledTaskAction -Execute $ExePath -WorkingDirectory $WorkingDirectory
        $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
        $principal = New-ScheduledTaskPrincipal -UserId ([System.Security.Principal.WindowsIdentity]::GetCurrent().Name) -LogonType Interactive
        $null = Register-ScheduledTask -TaskName $taskName -Action $action -Settings $settings -Principal $principal -Force -ErrorAction Stop
        try {
            Start-ScheduledTask -TaskName $taskName -ErrorAction Stop
            if (& $waitAndVerifyAlive 6) {
                return
            }
        } finally {
            Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
        }
    } catch {
        Write-Warning "Scheduled task launch failed ($($_.Exception.Message)); trying Start-Process..."
        Unregister-ScheduledTask -TaskName $taskName -Confirm:$false -ErrorAction SilentlyContinue
    }

    $proc = Start-Process -FilePath $ExePath -WorkingDirectory $WorkingDirectory -PassThru
    if (& $waitAndVerifyAlive 5) {
        return
    }
    if ($proc.HasExited) {
        throw "Launched $ExePath, but chori exited immediately with code $($proc.ExitCode)."
    }
    throw "Launched $ExePath, but chori process did not stay running."
}

# Stage the complete bundle before closing the running chori process so downtime
# is minimal and bin\ is never partially wiped if anything fails.
$StagingDir = Join-Path $Root "bin.staging"
if (-not $SwapOnly) {
    if (Test-Path $StagingDir) {
        Remove-Item -Path $StagingDir -Recurse -Force
    }
    New-Item -ItemType Directory -Force -Path $StagingDir | Out-Null
    Copy-Item -Path (Join-Path $OutDir "*") -Destination $StagingDir -Recurse -Force
} elseif (-not (Test-Path $StagingDir)) {
    throw "Staging directory $StagingDir not found for -SwapOnly."
}

# Clean up any leftover backup directories from previous runs.
Get-ChildItem -Path $Root -Filter "bin.old*" -Directory -ErrorAction SilentlyContinue | ForEach-Object {
    Remove-Item -Path $_.FullName -Recurse -Force -ErrorAction SilentlyContinue
}
$BackupDir = Join-Path $Root "bin.old"
if (Test-Path $BackupDir) {
    $BackupDir = Join-Path $Root ("bin.old." + (Get-Date -Format "yyyyMMddHHmmss"))
}

$ProcNames = @("chori", "chori_connect", "chori-core")
$elevatedSwapHandled = $false
try {
    try {
        Stop-ChoriProcesses -Names $ProcNames -TimeoutSeconds 10
    } catch {
        if ((-not $SwapOnly) -and (-not (Test-IsAdministrator)) -and ($_.Exception.Message -match "access denied")) {
            Write-Host "==> Running chori process is elevated; requesting Administrator permission (UAC) to update bin\ and relaunch..."
            $elevArgs = @(
                "-NoProfile",
                "-ExecutionPolicy", "Bypass",
                "-File", "`"$PSCommandPath`"",
                "-SwapOnly",
                "-NoLaunch"
            )
            $elevProc = Start-Process -FilePath "powershell.exe" -ArgumentList $elevArgs -Verb RunAs -Wait -PassThru -WindowStyle Hidden
            if ($elevProc.ExitCode -ne 0) {
                throw "Elevated bin\ swap exited with code $($elevProc.ExitCode). Existing bin\ was left intact."
            }
            $elevatedSwapHandled = $true
        } else {
            throw
        }
    }

    if (-not $elevatedSwapHandled) {
        $swapped = $false
        $swapDeadline = (Get-Date).AddSeconds(12)
        $lastSwapError = $null

        while (-not $swapped) {
            try {
                if (Test-Path $BinDir) {
                    Move-Item -Path $BinDir -Destination $BackupDir -Force -ErrorAction Stop
                    try {
                        Move-Item -Path $StagingDir -Destination $BinDir -Force -ErrorAction Stop
                    } catch {
                        if ((Test-Path $BackupDir) -and -not (Test-Path $BinDir)) {
                            Move-Item -Path $BackupDir -Destination $BinDir -Force -ErrorAction SilentlyContinue
                        }
                        throw
                    }
                } else {
                    Move-Item -Path $StagingDir -Destination $BinDir -Force -ErrorAction Stop
                }
                $swapped = $true
            } catch {
                $lastSwapError = $_
                if ((Get-Date) -ge $swapDeadline) {
                    break
                }
                Stop-ChoriProcesses -Names $ProcNames -TimeoutSeconds 3
                Start-Sleep -Milliseconds 250
            }
        }

        if (-not $swapped) {
            if (Test-Path $BinDir) {
                try {
                    Move-BinContentsWithRollback -BinDir $BinDir -BackupDir $BackupDir -StagingDir $StagingDir -ProcNames $ProcNames -TimeoutSeconds 6
                    $swapped = $true
                } catch {
                    throw "Failed to update $BinDir (existing installation was preserved): $($_.Exception.Message)"
                }
            } else {
                throw $lastSwapError
            }
        }
    }
} finally {
    if (Test-Path $StagingDir) {
        Remove-Item -Path $StagingDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

if (-not $elevatedSwapHandled) {
    if (Test-Path $BackupDir) {
        for ($i = 1; $i -le 10; $i++) {
            try {
                Remove-Item -Path $BackupDir -Recurse -Force -ErrorAction Stop
                break
            } catch {
                if ($i -eq 10) {
                    Write-Warning "Updated $BinDir, but old backup folder $BackupDir is still locked and will be cleaned on next build."
                } else {
                    Start-Sleep -Milliseconds 200
                }
            }
        }
    }
}

function Refresh-ShellIconCache {
    param([string]$ExePath)

    try {
        $shell32Type = 'ChoriBuildShell32'
        if (-not ($shell32Type -as [type])) {
            Add-Type -TypeDefinition @"
using System;
using System.Runtime.InteropServices;

public static class $shell32Type {
    [DllImport("shell32.dll", CharSet = CharSet.Unicode)]
    public static extern void SHChangeNotify(uint wEventId, uint uFlags, IntPtr dwItem1, IntPtr dwItem2);
}
"@
        }
        $SHCNE_UPDATEITEM = 0x00002000
        $SHCNE_ASSOCCHANGED = 0x08000000
        $SHCNF_PATHW = 0x0005
        $SHCNF_IDLIST = 0x0000

        $exePtr = [System.Runtime.InteropServices.Marshal]::StringToHGlobalUni($ExePath)
        try {
            [ChoriBuildShell32]::SHChangeNotify($SHCNE_UPDATEITEM, $SHCNF_PATHW, $exePtr, [IntPtr]::Zero)
        } finally {
            [System.Runtime.InteropServices.Marshal]::FreeHGlobal($exePtr)
        }

        $shortcutRoots = @(
            (Join-Path $env:APPDATA "Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar"),
            (Join-Path $env:APPDATA "Microsoft\Windows\Start Menu"),
            [Environment]::GetFolderPath("Desktop")
        )
        $wsh = New-Object -ComObject WScript.Shell
        foreach ($rootDir in $shortcutRoots) {
            if (-not $rootDir -or -not (Test-Path $rootDir)) { continue }
            foreach ($lnkFile in (Get-ChildItem -Path $rootDir -Recurse -Filter "*.lnk" -ErrorAction SilentlyContinue)) {
                try {
                    $sc = $wsh.CreateShortcut($lnkFile.FullName)
                    if ($sc.TargetPath -and ($sc.TargetPath -ieq $ExePath)) {
                        $lnkFile.LastWriteTime = Get-Date
                        $lnkPtr = [System.Runtime.InteropServices.Marshal]::StringToHGlobalUni($lnkFile.FullName)
                        try {
                            [ChoriBuildShell32]::SHChangeNotify($SHCNE_UPDATEITEM, $SHCNF_PATHW, $lnkPtr, [IntPtr]::Zero)
                        } finally {
                            [System.Runtime.InteropServices.Marshal]::FreeHGlobal($lnkPtr)
                        }
                    }
                } catch {}
            }
        }

        [ChoriBuildShell32]::SHChangeNotify($SHCNE_ASSOCCHANGED, $SHCNF_IDLIST, [IntPtr]::Zero, [IntPtr]::Zero)
    } catch {
        Write-Warning "Shell icon notify skipped ($($_.Exception.Message))."
    }

    $ie4uinit = Join-Path $env:SystemRoot "System32\ie4uinit.exe"
    if (Test-Path $ie4uinit) {
        try {
            Start-Process -FilePath $ie4uinit -ArgumentList "-show" -NoNewWindow -Wait -ErrorAction SilentlyContinue
        } catch {}
    }
}

Write-Host "==> Done (Windows release bundle): $FinalExe"

if (-not $SwapOnly) {
    Refresh-ShellIconCache -ExePath $FinalExe
}

if (-not $NoLaunch) {
    Write-Host "==> Opening new version: $FinalExe"
    Start-ChoriDesktopApp -ExePath $FinalExe -WorkingDirectory $BinDir
}
