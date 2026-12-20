param(
    [Parameter(Mandatory = $true)][string]$Source,
    [Parameter(Mandatory = $true)][string]$Destination,
    [ValidateRange(1, 40)][int]$Attempts = 12,
    [ValidateRange(50, 1000)][int]$DelayMilliseconds = 250
)

$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System.Runtime.InteropServices;
public static class AideBootstrapFileMove {
    [DllImport("kernel32.dll", EntryPoint = "MoveFileExW", CharSet = CharSet.Unicode,
        ExactSpelling = true, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static extern bool Move(string source, string destination, uint flags);
}
'@

$sourcePath = [IO.Path]::GetFullPath($Source)
$destinationPath = [IO.Path]::GetFullPath($Destination)
for ($attempt = 1; $attempt -le $Attempts; $attempt++) {
    # Replace the destination in one rename. A failed attempt leaves it in place.
    if ([AideBootstrapFileMove]::Move($sourcePath, $destinationPath, 0x9)) { exit 0 }
    $code = [Runtime.InteropServices.Marshal]::GetLastWin32Error()
    # Windows can briefly deny a rename while an executable is being released.
    if ($code -notin @(5, 32, 33) -or $attempt -eq $Attempts) {
        [Console]::Error.WriteLine("Native launcher activation failed with Windows error $code after $attempt attempt(s).")
        exit 1
    }
    if ($attempt -eq 1) { Write-Host 'Waiting for Windows to release the launcher file...' }
    Start-Sleep -Milliseconds $DelayMilliseconds
}
exit 1
