#Requires -Version 5.1
#Requires -RunAsAdministrator
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidateSet('Install', 'Uninstall')]
    [string] $Action,

    [string] $OwnerSID,
    [string] $ExpectedTunviSignerThumbprint,
    [string] $ProbeDNS,
    [switch] $EnableNativeAcceptance
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (-not [Environment]::Is64BitProcess) { throw 'Use native 64-bit Windows PowerShell.' }

$ServiceName = 'TunviVPN'
$ServiceKey = "HKLM:\SYSTEM\CurrentControlSet\Services\$ServiceName"
$Parameters = Join-Path $ServiceKey 'Parameters'
$ProgramFiles = [Environment]::GetFolderPath([Environment+SpecialFolder]::ProgramFiles)
if (-not [IO.Path]::IsPathRooted($ProgramFiles) -or $ProgramFiles -notmatch '^[A-Z]:\\') {
    throw 'The Windows Program Files path is unavailable.'
}
$Root = Join-Path $ProgramFiles 'Tunvi'
$VPN = Join-Path $Root 'VPN'
$App = Join-Path $Root 'Tunvi.exe'
$Service = Join-Path $VPN 'tunvi-windows-service.exe'
$DLL = Join-Path $VPN 'wintun.dll'
$License = Join-Path $VPN 'Wintun-LICENSE.txt'
$BinaryPath = '"' + $Service + '"'
$TrustedOwners = @('S-1-5-18', 'S-1-5-32-544', 'S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464')
$sc = Join-Path ([Environment]::SystemDirectory) 'sc.exe'

function Assert-Protected([string] $Path, [bool] $Directory, [bool] $DriveRoot = $false) {
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -ne $Directory -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Unexpected file type or reparse point: $Path"
    }
    $acl = Get-Acl -LiteralPath $Path
    if ($acl.GetOwner([Security.Principal.SecurityIdentifier]).Value -notin $TrustedOwners) {
        throw "Unexpected owner: $Path"
    }
    # Allow a volume root to grant creation of unrelated files/directories,
    # but not deletion or modification of existing protected descendants.
    $mask = 0x520D0150
    if (-not $DriveRoot) { $mask = $mask -bor 6 }
    foreach ($rule in $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])) {
        if ($rule.AccessControlType -eq 'Allow' -and
            -not ($rule.PropagationFlags -band [Security.AccessControl.PropagationFlags]::InheritOnly) -and
            ($rule.FileSystemRights -band $mask) -and $rule.IdentityReference.Value -notin $TrustedOwners) {
            throw "Untrusted modification rights: $Path"
        }
    }
}

function New-ProtectedDirectory([string] $Path) {
    if (Test-Path -LiteralPath $Path) { throw "Refusing to use an existing directory: $Path" }
    $acl = [Security.AccessControl.DirectorySecurity]::new()
    $acl.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)')
    [void] [IO.Directory]::CreateDirectory($Path, $acl)
    Assert-Protected $Path $true
}

function Copy-Protected([string] $SourceName, [string] $Destination) {
    $acl = [Security.AccessControl.FileSecurity]::new()
    $acl.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)')
    $source = [IO.File]::OpenRead((Join-Path $PSScriptRoot $SourceName))
    try {
        $rights = [Security.AccessControl.FileSystemRights]::Write -bor [Security.AccessControl.FileSystemRights]::Synchronize
        $output = [IO.FileStream]::new($Destination, [IO.FileMode]::CreateNew,
            $rights, [IO.FileShare]::None,
            65536, [IO.FileOptions]::None, $acl)
        try { $source.CopyTo($output) } finally { $output.Dispose() }
    } finally { $source.Dispose() }
    Assert-Protected $Destination $false
}

function Assert-Signature([string] $Path, [string] $Thumbprint = '') {
    $sig = Get-AuthenticodeSignature -LiteralPath $Path
    if ($sig.Status -ne 'Valid' -or ($Thumbprint -ne '' -and $sig.SignerCertificate.Thumbprint -ne $Thumbprint)) {
        throw "A trusted Authenticode signature with the expected signer is required: $Path"
    }
}

function Assert-ScmIdentity {
    $info = Get-CimInstance Win32_Service -Filter "Name='$ServiceName'"
    if ($null -eq $info -or $info.PathName -ne $BinaryPath -or $info.StartName -ne 'LocalSystem' -or
        $info.ServiceType -ne 'Own Process') {
        throw 'The existing SCM entry does not match the Tunvi preview service.'
    }
}

function Stop-AndRemoveService {
    Assert-ScmIdentity
    $runner = Get-Service -Name $ServiceName
    try {
        if ($runner.Status -ne 'Stopped') {
            $runner.Stop()
            $runner.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Stopped, [TimeSpan]::FromSeconds(35))
        }
    } finally { $runner.Dispose() }
    if (Test-Path -LiteralPath $Parameters) {
        $key = Get-Item -LiteralPath $Parameters
        try {
            if ('NativeVPNRollbackV1' -in $key.GetValueNames()) {
                throw 'Service cleanup has not been confirmed. The installation and rollback record were retained.'
            }
        } finally { $key.Dispose() }
    }
    & $sc delete $ServiceName
    if ($LASTEXITCODE -ne 0) { throw "SCM removal failed with exit code $LASTEXITCODE." }
    $until = [DateTime]::UtcNow.AddSeconds(10)
    while ((Test-Path -LiteralPath $ServiceKey) -and [DateTime]::UtcNow -lt $until) {
        Start-Sleep -Milliseconds 200
    }
    if (Test-Path -LiteralPath $ServiceKey) { throw 'SCM still holds the registration. Close Services and retry after it releases the service.' }
}

function Remove-OwnedFiles {
    # Never recursively remove anything: unrelated files and profile stores
    # must remain untouched, including on an interrupted install.
    foreach ($file in @($Service, $DLL, $License, $App)) {
        if (Test-Path -LiteralPath $file) {
            Assert-Protected $file $false
            [IO.File]::Delete($file)
        }
    }
    foreach ($dir in @($VPN, $Root)) {
        if ((Test-Path -LiteralPath $dir) -and @(Get-ChildItem -LiteralPath $dir -Force).Count -eq 0) {
            [IO.Directory]::Delete($dir, $false)
        }
    }
}

for ($dir = $ProgramFiles; $dir; $dir = [IO.Path]::GetDirectoryName($dir)) {
    Assert-Protected $dir $true ($dir -eq [IO.Path]::GetPathRoot($dir))
}

if ($Action -eq 'Uninstall') {
    if ($EnableNativeAcceptance -or $ProbeDNS -ne '') {
        throw 'Native acceptance options apply only to Install.'
    }
    Assert-Protected $Root $true
    Assert-Protected $VPN $true
    Stop-AndRemoveService
    Remove-OwnedFiles
    Write-Output 'Tunvi preview service removed. User profiles were not changed.'
    return
}

if ($ExpectedTunviSignerThumbprint -notmatch '^[A-Fa-f0-9]{40}$') {
    throw 'Supply the trusted Tunvi release signer thumbprint, verified outside the package.'
}
Assert-Signature $PSCommandPath $ExpectedTunviSignerThumbprint
if ($OwnerSID -notmatch '^(S-1-5-21|S-1-12-1)(-[0-9]{1,10}){4}$' -or
    [Security.Principal.SecurityIdentifier]::new($OwnerSID).Value -cne $OwnerSID) {
    throw 'Supply the canonical account SID of the unprivileged Tunvi user.'
}
if ($EnableNativeAcceptance) {
    if ($ProbeDNS -eq '') { throw 'Native acceptance requires an explicit controlled IPv4 ProbeDNS.' }
    $probeIP = [Net.IPAddress]::Parse($ProbeDNS)
    if ($probeIP.AddressFamily -ne 'InterNetwork' -or $ProbeDNS -ne $probeIP.ToString()) {
        throw 'ProbeDNS must be the canonical IPv4 address of a controlled resolver.'
    }
} elseif ($ProbeDNS -ne '') {
    throw 'ProbeDNS is only accepted with the explicit -EnableNativeAcceptance switch.'
}
if ((Test-Path -LiteralPath $Root) -or (Test-Path -LiteralPath $ServiceKey) -or
    (Get-Service -Name $ServiceName -ErrorAction SilentlyContinue)) {
    throw 'An existing Tunvi installation or service was found. Remove it through the trusted installer first.'
}

$architectures = @(Get-CimInstance Win32_Processor | Select-Object -ExpandProperty Architecture -Unique)
if ($architectures.Count -ne 1) { throw 'The native Windows architecture is ambiguous.' }
$dllHash = switch ($architectures[0]) {
    9 { 'E5DA8447DC2C320EDC0FC52FA01885C103DE8C118481F683643CACC3220DAFCE' }
    12 { 'F7BA89005544BE9D85231A9E0D5F23B2D15B3311667E2DAD0DEBD344918A3F80' }
    default { throw 'This preview requires Windows amd64 or arm64.' }
}
$createdRoot = $false
$createdService = $false
try {
    New-ProtectedDirectory $Root
    $createdRoot = $true
    New-ProtectedDirectory $VPN
    Copy-Protected 'Tunvi.exe' $App
    Copy-Protected 'tunvi-windows-service.exe' $Service
    Copy-Protected 'wintun.dll' $DLL
    Copy-Protected 'Wintun-LICENSE.txt' $License
    Assert-Signature $App $ExpectedTunviSignerThumbprint
    Assert-Signature $Service $ExpectedTunviSignerThumbprint
    Assert-Signature $DLL
    if ((Get-FileHash -LiteralPath $DLL -Algorithm SHA256).Hash -ne $dllHash) {
        throw 'The Wintun DLL does not match the pinned native architecture and release.'
    }
    $runner = New-Service -Name $ServiceName -DisplayName 'Tunvi VPN Preview' -BinaryPathName $BinaryPath `
        -StartupType Automatic -Description 'LocalSystem owner of the Tunvi Windows VPN preview'
    $createdService = $true
    $runner.Dispose()
    Assert-ScmIdentity
    [void] (New-Item -Path $Parameters)
    $acl = [Security.AccessControl.RegistrySecurity]::new()
    $acl.SetSecurityDescriptorSddlForm('O:BAG:BAD:P(A;;KA;;;SY)(A;;KA;;;BA)')
    Set-Acl -LiteralPath $Parameters -AclObject $acl
    [void] (New-ItemProperty -LiteralPath $Parameters -Name OwnerSID -PropertyType String -Value $OwnerSID)
    if ($EnableNativeAcceptance) {
        [void] (New-ItemProperty -LiteralPath $Parameters -Name ProbeDNS -PropertyType String -Value $ProbeDNS)
        [void] (New-ItemProperty -LiteralPath $Parameters -Name NativeAcceptance -PropertyType DWord -Value 1)
    }
    $runner = Get-Service -Name $ServiceName
    try {
        $runner.Start()
        $runner.WaitForStatus([ServiceProcess.ServiceControllerStatus]::Running, [TimeSpan]::FromSeconds(15))
    } finally { $runner.Dispose() }
} catch {
    try {
        if ($createdService) { Stop-AndRemoveService }
        if ($createdRoot) { Remove-OwnedFiles }
    } catch {
        Write-Warning "Install rollback did not complete. Protected files were retained: $($_.Exception.Message)"
    }
    throw
}
Write-Output "Preview service installed. Launch $App from the owner's unelevated desktop."
if ($EnableNativeAcceptance) {
    Write-Warning 'Native VPN acceptance is enabled. Use only an isolated Windows test machine and a controlled Xray endpoint and DNS resolver.'
} else {
    Write-Output 'Native VPN startup is disabled.'
}
