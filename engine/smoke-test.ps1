# Smoke test for the multdnstt-engine sidecar JSON-lines RPC.
# Usage: powershell -ExecutionPolicy Bypass -File engine\smoke-test.ps1
$ErrorActionPreference = "Stop"
$exe = Join-Path $PSScriptRoot "bin\multdnstt-engine.exe"
$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = $exe
$psi.UseShellExecute = $false
$psi.RedirectStandardInput = $true
$psi.RedirectStandardOutput = $true
$psi.RedirectStandardError = $true
$psi.CreateNoWindow = $true
$p = [System.Diagnostics.Process]::Start($psi)

function Send-Rpc([int]$id, [string]$method, [string]$paramsJson = "{}") {
    $line = '{"id":' + $id + ',"method":"' + $method + '","params":' + $paramsJson + '}'
    $p.StandardInput.WriteLine($line)
    $p.StandardInput.Flush()
    while ($true) {
        $resp = $p.StandardOutput.ReadLine()
        if ($null -eq $resp) { throw "engine exited while waiting for $method" }
        $obj = $resp | ConvertFrom-Json
        if ($obj.id -eq $id) { return $obj }
    }
}

$config = @{
    strategy = "round_robin"; socksHost = "127.0.0.1"; socksPort = 18088; udpgwEnabled = $true; udpgwPort = 17300
    udpgwRemote = "127.0.0.1:7300"; stickyUdp = $true; mappedDns = $false; keepAliveSeconds = 10
    keepAliveTarget = "1.1.1.1:443"; utls = "default"; maxConns = 64; connectTimeoutSec = 5
    autoReconnect = $true; logLevel = "info"; sendBufferKb = 1024; recvBufferKb = 4096; cipher = "auto"
    compression = $false; tcpNoDelay = $true; maxReconnect = 5; kcpNoDelay = $false
    dnsPollIntervalMs = 500; dnsMaxPollIntervalMs = 10000
    clones = @(@{
        id = "smoke-1"; name = "smoke"; profileId = "p1"; enabled = $false; priority = 10; weight = 1
        domain = "t.example.com"; publicKey = ("00" * 32); sshHost = "127.0.0.1"; sshPort = 22
        sshUser = "root"; sshPassword = ""; sshPrivateKey = ""; keepAliveTarget = ""
        resolvers = @(@{ id = "r1"; name = "CF"; address = "1.1.1.1:53"; type = "udp" })
    })
} | ConvertTo-Json -Depth 8 -Compress
$createParams = @{ configJson = $config } | ConvertTo-Json -Compress

$r = Send-Rpc 1 "version"; "version => " + ($r.result | ConvertTo-Json -Compress)
$r = Send-Rpc 2 "create" $createParams; "create  => ok=" + $r.ok + " " + $r.error
$r = Send-Rpc 3 "start"; "start   => ok=" + $r.ok + " " + ($r.result | ConvertTo-Json -Compress) + " " + $r.error
Start-Sleep -Milliseconds 400
$r = Send-Rpc 4 "snapshot"; "snapshot=> running=" + $r.result.running + " socks=" + $r.result.socksAddr + " clones=" + $r.result.clones.Count + " state=" + $r.result.clones[0].state
$r = Send-Rpc 5 "drainLogs"; "logs    => count=" + $r.result.Count + " first=" + $r.result[0].msg
$r = Send-Rpc 6 "updateConfig" $createParams; "update  => " + ($r.result | ConvertTo-Json -Compress)
$r = Send-Rpc 7 "ping" '{"request":{"target":"1.1.1.1:443","timeoutMs":1500,"includeResolvers":false}}'; "ping    => ok=" + $r.ok + " msg=" + $r.result.message
$r = Send-Rpc 8 "setBindInterface" '{"ifIndex":0}'; "bind    => " + ($r.result | ConvertTo-Json -Compress)
$r = Send-Rpc 9 "tunStatus"; "tun     => " + ($r.result | ConvertTo-Json -Compress)
$r = Send-Rpc 10 "stop"; "stop    => " + ($r.result | ConvertTo-Json -Compress)
$r = Send-Rpc 11 "shutdown"; "shutdown=> ok=" + $r.ok
$p.WaitForExit(3000) | Out-Null
if (-not $p.HasExited) { $p.Kill() }
"--- stderr ---"
$p.StandardError.ReadToEnd()
