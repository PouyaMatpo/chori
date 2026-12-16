# Signs unsigned files with the certificate in CERT_FILE and CERT_PASSWORD.
$ErrorActionPreference = "Stop"
$signtool = Get-ChildItem "${env:ProgramFiles(x86)}\Windows Kits\10\bin\10.*\x64\signtool.exe" |
    Sort-Object { [version]$_.Directory.Parent.Name } | Select-Object -Last 1
foreach ($file in $args) {
    if ((Get-AuthenticodeSignature $file).Status -eq "Valid") { continue }
    for ($i = 1; ; $i++) {
        & $signtool sign /q /fd SHA256 /f $env:CERT_FILE /p $env:CERT_PASSWORD /tr http://timestamp.digicert.com /td SHA256 $file
        if ($LASTEXITCODE -eq 0) { break }
        if ($i -eq 4) { throw "Could not sign $file" }
        Start-Sleep 5
    }
}