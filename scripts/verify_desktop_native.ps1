# Run only a development executable. Use an empty, per-run profile and point
# the browser runtime override at an empty folder without touching the system.
param([Parameter(Mandatory)][string] $Executable)

$ErrorActionPreference = 'Stop'
# MainWindowHandle ignores hidden windows. Scope the lookup and close message
# to the exact process started by this check, even when a user copy is open.
if (!('NativeWindowCheck' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class NativeWindowCheck {
    delegate bool Callback(IntPtr window, IntPtr arg);
    [DllImport("user32.dll")] static extern bool EnumWindows(Callback callback, IntPtr arg);
    [DllImport("user32.dll")] static extern uint GetWindowThreadProcessId(IntPtr window, out uint pid);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern IntPtr FindWindowExW(IntPtr parent, IntPtr after, string className, string name);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] static extern int GetWindowText(IntPtr window, StringBuilder value, int length);
    [DllImport("user32.dll")] static extern bool PostMessageW(IntPtr window, uint message, IntPtr w, IntPtr l);
    [DllImport("user32.dll")] static extern IntPtr SendMessageTimeoutW(IntPtr window, uint message, IntPtr w, IntPtr l, uint flags, uint timeout, out IntPtr result);
    public static bool Check(uint pid, bool close) {
        bool found = false;
        EnumWindows((window, arg) => {
            uint owner;
            GetWindowThreadProcessId(window, out owner);
            if (owner != pid) return true;
            var title = new StringBuilder(128);
            GetWindowText(window, title, title.Capacity);
            if (title.ToString() != "FineSub Knowledge Hub") return true;
            if (FindWindowExW(window, IntPtr.Zero, "MyGoSurface", null) == IntPtr.Zero) return true;
            IntPtr ignored;
            found = close ? PostMessageW(window, 16, IntPtr.Zero, IntPtr.Zero) :
                SendMessageTimeoutW(window, 0, IntPtr.Zero, IntPtr.Zero, 2, 2000, out ignored) != IntPtr.Zero;
            return !found;
        }, IntPtr.Zero);
        return found;
    }
}
'@
}
$exe = (Resolve-Path -LiteralPath $Executable).Path
$profileRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("finesub-native-" + [guid]::NewGuid().ToString("N"))
$envs = @{}
foreach ($key in 'APPDATA','LOCALAPPDATA','WEBVIEW2_BROWSER_EXECUTABLE_FOLDER') {
    $dir = Join-Path $profileRoot $key
    New-Item -ItemType Directory -Path $dir -Force | Out-Null
    $envs[$key] = $dir
}
$process = Start-Process -FilePath $exe -WorkingDirectory $profileRoot -WindowStyle Hidden -Environment $envs -PassThru
try {
    $deadline = [datetime]::UtcNow.AddSeconds(30)
    do {
        Start-Sleep -Milliseconds 250
        $process.Refresh()
        if ($process.HasExited) { throw "Exited before opening the native window ($($process.ExitCode))" }
        $ready = [NativeWindowCheck]::Check($process.Id, $false)
    } while (!$ready -and [datetime]::UtcNow -lt $deadline)
    if (!$ready) { throw 'No responsive FineSub Knowledge Hub window with a MyGoSurface child' }
    for ($i = 0; $i -lt 4; $i++) {
        Start-Sleep -Milliseconds 500
        $process.Refresh()
        if ($process.HasExited -or ![NativeWindowCheck]::Check($process.Id, $false)) { throw 'Native window did not respond' }
        $children = Get-CimInstance -ClassName Win32_Process -Filter "ParentProcessId=$($process.Id)"
        if ($children | Where-Object { $_.Name -like '*webview*' }) { throw 'Unexpected browser child process' }
        if ($process.Modules.ModuleName -like '*webview*') { throw 'Unexpected WebView module' }
    }
    if (![NativeWindowCheck]::Check($process.Id, $true) -or !$process.WaitForExit(10000) -or $process.ExitCode -ne 0) {
        throw 'The native window did not close cleanly'
    }
    Write-Output "PASS  FineSub Knowledge Hub  pid=$($process.Id)  responsive MyGoSurface, no WebView child or module, clean exit"
} finally {
    if (!$process.HasExited) { $process.Kill() }
    $process.Dispose()
    $fullPath = (Resolve-Path -LiteralPath $profileRoot).Path
    if ($fullPath -eq $profileRoot -and (Split-Path -Leaf $fullPath) -match '^finesub-native-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $fullPath -Recurse -Force
    }
}
