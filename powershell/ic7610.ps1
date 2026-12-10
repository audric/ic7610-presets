#requires -Version 5.1
<#
ic7610.ps1 - phone / FT8 presets for the Icom IC-7610 over the LAN.

  ic7610.ps1 status            show what the radio is set to now
  ic7610.ps1 save phone        memorize the current radio settings as "phone"
  ic7610.ps1 save ft8_lan          memorize the current radio settings as "ft8_lan"
  ic7610.ps1 load phone        put the "phone" settings back on the radio
  ic7610.ps1 load ft8_lan -Freq    same for "ft8_lan", and also restore the frequency

Any preset name works; each is stored as <name>.json next to this script.
Login details are in ic7610.config.json next to this script.
Runs on Windows PowerShell 5.1 and on PowerShell 7 (Windows or Linux).
The script never keys the transmitter.

Copyright (C) 2026 Audric IW1GEU. License: GPL-3.0-or-later.
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)][ValidateSet('status', 'save', 'load', 'help')][string]$Command = 'help',
    [Parameter(Position = 1)][string]$Name,
    [switch]$Freq,
    [string]$Config
)

$ErrorActionPreference = 'Stop'
$Here = Split-Path -Parent $MyInvocation.MyCommand.Path
if (-not $Config) { $Config = Join-Path $Here 'ic7610.config.json' }

# ---------------------------------------------------------------- settings table
# Each setting is one CI-V command. Reading sends Cmd and gets Cmd + value back;
# writing sends Cmd + value. Values are kept as hex text exactly as the radio sends them.
# Menu = $true marks SET-menu items (CI-V 1A 05 xxxx): their numbers are specific to the
# IC-7610 firmware, so they are only written when "writeMenuItems" is true in the config.
$Items = @(
    @{ Key = 'mode';      Label = 'Mode / DATA / filter'; Cmd = '2600';     Len = 3; Kind = 'mode';  Pattern = '^(00|01|02|03|04|05|07|08|12|13)0[0-3]0[1-3]$' }
    @{ Key = 'freq';      Label = 'Frequency';            Cmd = '2500';     Len = 5; Kind = 'freq';  Pattern = '^[0-9]{10}$'; FreqOnly = $true }
    @{ Key = 'filterBw';  Label = 'Filter width (index)'; Cmd = '1A03';     Len = 1; Kind = 'raw';   Pattern = '^[0-4][0-9]$' }
    @{ Key = 'rfPower';   Label = 'RF power';             Cmd = '140A';     Len = 2; Kind = 'level'; Pattern = '^0[0-2][0-9]{2}$' }
    @{ Key = 'micGain';   Label = 'Mic gain';             Cmd = '140B';     Len = 2; Kind = 'level'; Pattern = '^0[0-2][0-9]{2}$' }
    @{ Key = 'comp';      Label = 'Speech compressor';    Cmd = '1644';     Len = 1; Kind = 'onoff'; Pattern = '^0[01]$' }
    @{ Key = 'compLevel'; Label = 'Compressor level';     Cmd = '140E';     Len = 2; Kind = 'level'; Pattern = '^0[0-2][0-9]{2}$' }
    @{ Key = 'agc';       Label = 'AGC';                  Cmd = '1612';     Len = 1; Kind = 'agc';   Pattern = '^0[1-3]$' }
    @{ Key = 'nb';        Label = 'Noise blanker';        Cmd = '1622';     Len = 1; Kind = 'onoff'; Pattern = '^0[01]$' }
    @{ Key = 'nr';        Label = 'Noise reduction';      Cmd = '1640';     Len = 1; Kind = 'onoff'; Pattern = '^0[01]$' }
    @{ Key = 'modOff';    Label = 'MOD input, DATA off';  Cmd = '1A050091'; Len = 1; Kind = 'mod';   Pattern = '^0[0-5]$';         Menu = $true }
    @{ Key = 'modData1';  Label = 'MOD input, DATA1';     Cmd = '1A050092'; Len = 1; Kind = 'mod';   Pattern = '^0[0-5]$';         Menu = $true }
    @{ Key = 'lanLevel';  Label = 'LAN MOD level';        Cmd = '1A050090'; Len = 2; Kind = 'level'; Pattern = '^0[0-2][0-9]{2}$'; Menu = $true }
    @{ Key = 'usbLevel';  Label = 'USB MOD level';        Cmd = '1A050089'; Len = 2; Kind = 'level'; Pattern = '^0[0-2][0-9]{2}$'; Menu = $true }
)

# ---------------------------------------------------------------- byte helpers
function HexToBytes([string]$h) {
    $b = New-Object byte[] ($h.Length / 2)
    for ($i = 0; $i -lt $b.Length; $i++) { $b[$i] = [Convert]::ToByte($h.Substring($i * 2, 2), 16) }
    return , $b
}
function BytesToHex([byte[]]$b) {
    $sb = New-Object System.Text.StringBuilder
    foreach ($x in $b) { [void]$sb.Append($x.ToString('X2')) }
    return $sb.ToString()
}
function Put16LE($b, [int]$o, [int]$v) { $b[$o] = [byte]($v -band 0xFF); $b[$o + 1] = [byte](($v -shr 8) -band 0xFF) }
function Put16BE($b, [int]$o, [int]$v) { $b[$o + 1] = [byte]($v -band 0xFF); $b[$o] = [byte](($v -shr 8) -band 0xFF) }
function Put32LE($b, [int]$o, [long]$v) { for ($i = 0; $i -lt 4; $i++) { $b[$o + $i] = [byte](($v -shr (8 * $i)) -band 0xFF) } }
function Put32BE($b, [int]$o, [long]$v) { for ($i = 0; $i -lt 4; $i++) { $b[$o + 3 - $i] = [byte](($v -shr (8 * $i)) -band 0xFF) } }
function Get16LE($b, [int]$o) { return [int]$b[$o] + ([int]$b[$o + 1] -shl 8) }
function Get16BE($b, [int]$o) { return [int]$b[$o + 1] + ([int]$b[$o] -shl 8) }
function Get32LE($b, [int]$o) { return [long]$b[$o] + ([long]$b[$o + 1] -shl 8) + ([long]$b[$o + 2] -shl 16) + ([long]$b[$o + 3] -shl 24) }
function GetText($b, [int]$o, [int]$n) {
    $end = $o
    while ($end -lt ($o + $n) -and $b[$end] -ne 0) { $end++ }
    return [System.Text.Encoding]::ASCII.GetString($b, $o, $end - $o)
}

# Icom's fixed scrambling of user name and password in the login packet.
$PassTable = HexToBytes ('475D4C42662023464E57453D677660416239592D687E' +
                         '7C657D4929727378216E5A5E4A3E712C2A543C3A634F' +
                         '437527795B3570486B566F34326C30616D7B2F4B6438' +
                         '2B2E50403F55333725772426746A28534D69225C4431' +
                         '36583B7A515F52')
function Encode-Login([string]$s) {
    $out = New-Object byte[] 16
    for ($i = 0; $i -lt $s.Length -and $i -lt 16; $i++) {
        $p = [int][char]$s[$i] + $i
        if ($p -gt 126) { $p = 32 + ($p % 127) }
        $out[$i] = $PassTable[$p - 32]
    }
    return , $out
}

# ---------------------------------------------------------------- UDP streams
$script:Clock = [System.Diagnostics.Stopwatch]::StartNew()
$script:Streams = New-Object System.Collections.ArrayList
$script:Ctl = $null
$script:Civ = $null
$script:AuthSeq = 0x30
$script:TokReq = Get-Random -Minimum 1 -Maximum 0xFFFF
$script:Token = New-Object byte[] 4
$script:LoginResp = $null
$script:Caps = $null
$script:ConnInfo = $null
$script:Status = $null
$script:CivAddr = 0x98
$script:CivSeq = 0
$script:CivBuf = New-Object 'System.Collections.Generic.List[byte]'
$script:Frames = New-Object System.Collections.ArrayList
$script:Reply = $null
$script:ClientName = 'ic7610-ps'

function New-Stream([string]$name) {
    $udp = New-Object System.Net.Sockets.UdpClient([System.Net.Sockets.AddressFamily]::InterNetwork)
    $udp.Client.Bind((New-Object System.Net.IPEndPoint([System.Net.IPAddress]::Any, 0)))
    $s = @{
        Name = $name; Udp = $udp; LocalPort = $udp.Client.LocalEndPoint.Port
        MyId = [long](Get-Random -Minimum 0x10000 -Maximum 0x7FFFFFFF); RemoteId = [long]0
        Seq = 1; PingSeq = 0; Sent = @{}
        GotHere = $false; GotReady = $false; Up = $false; Gone = $false
        LastIdle = [long]0; LastPing = [long]0
    }
    return $s
}
function Send-Raw($s, [byte[]]$b) {
    try { [void]$s.Udp.Send($b, $b.Length) } catch { }
}
function New-Packet($s, [int]$len) {
    $b = New-Object byte[] $len
    Put32LE $b 0 $len
    Put32LE $b 8 $s.MyId
    Put32LE $b 12 $s.RemoteId
    return , $b
}
function Send-Control($s, [int]$type, [int]$seq) {
    $b = New-Packet $s 0x10
    Put16LE $b 4 $type
    Put16LE $b 6 $seq
    Send-Raw $s $b
}
function Send-Tracked($s, [byte[]]$b) {
    $seq = $s.Seq
    Put16LE $b 6 $seq
    $s.Sent[$seq] = $b
    $old = ($seq - 400) -band 0xFFFF
    if ($s.Sent.ContainsKey($old)) { $s.Sent.Remove($old) }
    $s.Seq = ($seq + 1) -band 0xFFFF
    Send-Raw $s $b
}
function Send-Idle($s) { Send-Tracked $s (New-Packet $s 0x10) }
function Send-Ping($s) {
    $b = New-Packet $s 0x15
    Put16LE $b 4 7
    Put16LE $b 6 $s.PingSeq
    Put32LE $b 0x11 ($script:Clock.ElapsedMilliseconds -band 0x7FFFFFFF)
    Send-Raw $s $b
}
function Resend($s, [int]$seq) {
    if ($s.Sent.ContainsKey($seq)) { Send-Raw $s $s.Sent[$seq] }
    else { Send-Control $s 0 $seq }
}

function Receive-Packet($s, [byte[]]$p) {
    $len = $p.Length
    if ($len -lt 0x10) { return }
    $type = Get16LE $p 4
    if ($type -eq 4 -and $len -eq 0x10) { $s.RemoteId = Get32LE $p 8; $s.GotHere = $true; return }
    if ($type -eq 6 -and $len -eq 0x10) { $s.GotReady = $true; return }
    if ($type -eq 5) { $s.Gone = $true; return }
    if ($type -eq 7 -and $len -eq 0x15) {
        if ($p[0x10] -eq 0) {
            # The radio pings us: answer with the same sequence number and time.
            $b = New-Packet $s 0x15
            Put16LE $b 4 7
            $b[6] = $p[6]; $b[7] = $p[7]
            $b[0x10] = 1
            [Array]::Copy($p, 0x11, $b, 0x11, 4)
            Send-Raw $s $b
        }
        else { $s.PingSeq = ($s.PingSeq + 1) -band 0xFFFF }
        return
    }
    if ($type -eq 1) {
        # The radio asks for packets it missed.
        if ($len -eq 0x10) { Resend $s (Get16LE $p 6) }
        else { for ($o = 0x10; $o + 1 -lt $len; $o += 2) { Resend $s (Get16LE $p $o) } }
        return
    }
    if ($type -ne 0 -or $len -le 0x10) { return }

    if ($s.Name -eq 'control') {
        if ($len -eq 0x60) { $script:LoginResp = $p }
        elseif ($len -eq 0x50) { $script:Status = $p }
        elseif ($len -eq 0x90) { $script:ConnInfo = $p }
        elseif ($len -ge 0xA8 -and (($len - 0x42) % 0x66) -eq 0) { $script:Caps = $p }
        return
    }
    # CI-V stream: 0x15 byte header, then raw CI-V bytes.
    if ($len -gt 0x15 -and $p[0x10] -eq 0xC1) {
        $n = Get16LE $p 0x11
        if ($n -gt ($len - 0x15)) { $n = $len - 0x15 }
        for ($i = 0; $i -lt $n; $i++) { $script:CivBuf.Add($p[0x15 + $i]) }
        while ($true) {
            $end = $script:CivBuf.IndexOf([byte]0xFD)
            if ($end -lt 0) { break }
            $raw = $script:CivBuf.GetRange(0, $end).ToArray()
            $script:CivBuf.RemoveRange(0, $end + 1)
            $st = 0
            while ($st -lt $raw.Length -and $raw[$st] -eq 0xFE) { $st++ }
            if (($raw.Length - $st) -ge 3) {
                $body = New-Object byte[] ($raw.Length - $st - 2)
                [Array]::Copy($raw, $st + 2, $body, 0, $body.Length)
                [void]$script:Frames.Add(@{ Dst = $raw[$st]; Src = $raw[$st + 1]; Body = $body })
            }
        }
    }
}

# Service every open stream for up to $Ms milliseconds, or until $Until returns true.
function Pump([int]$Ms, [scriptblock]$Until) {
    $end = $script:Clock.ElapsedMilliseconds + $Ms
    while ($true) {
        foreach ($pumpS in $script:Streams) {
            while ($pumpS.Udp.Available -gt 0) {
                $ep = New-Object System.Net.IPEndPoint([System.Net.IPAddress]::Any, 0)
                try { $pumpP = $pumpS.Udp.Receive([ref]$ep) } catch { break }
                Receive-Packet $pumpS $pumpP
            }
            if ($pumpS.Up) {
                $now = $script:Clock.ElapsedMilliseconds
                if (($now - $pumpS.LastIdle) -ge 100) { Send-Idle $pumpS; $pumpS.LastIdle = $now }
                if (($now - $pumpS.LastPing) -ge 500) { Send-Ping $pumpS; $pumpS.LastPing = $now }
            }
        }
        if ($Until -and (& $Until)) { return $true }
        if ($script:Clock.ElapsedMilliseconds -ge $end) { return $false }
        Start-Sleep -Milliseconds 5
    }
}

function Open-Stream($s, [string]$what) {
    for ($i = 0; $i -lt 8 -and -not $s.GotHere; $i++) {
        Send-Control $s 3 0
        [void](Pump 500 { $s.GotHere })
    }
    if (-not $s.GotHere) { throw "No answer from the radio on the $what port. Check the address and that Network Control is ON in the radio's SET > Network menu." }
    Send-Control $s 6 1
    if (-not (Pump 3000 { $s.GotReady })) { throw "The radio answered on the $what port but did not complete the handshake." }
    $s.Up = $true
}

function Set-Auth([byte[]]$b, [int]$requestType) {
    Put32BE $b 0x10 ($b.Length - 0x10)
    $b[0x14] = 1
    $b[0x15] = [byte]$requestType
    Put16BE $b 0x16 $script:AuthSeq
    $script:AuthSeq = ($script:AuthSeq + 1) -band 0xFFFF
    Put16LE $b 0x1A $script:TokReq
    [Array]::Copy($script:Token, 0, $b, 0x1C, 4)
}
function Send-Token([int]$requestType) {
    $b = New-Packet $script:Ctl 0x40
    Set-Auth $b $requestType
    Put16BE $b 0x24 0x0798
    Send-Tracked $script:Ctl $b
}
function Send-OpenClose([bool]$open) {
    $b = New-Packet $script:Civ 0x16
    $b[0x10] = 0xC0; $b[0x11] = 0x01
    Put16BE $b 0x13 $script:CivSeq
    $script:CivSeq = ($script:CivSeq + 1) -band 0xFFFF
    if ($open) { $b[0x15] = 0x04 } else { $b[0x15] = 0x00 }
    Send-Tracked $script:Civ $b
}

function Connect-Radio($cfg) {
    $port = 50001
    if ($cfg.controlPort) { $port = [int]$cfg.controlPort }

    $script:Ctl = New-Stream 'control'
    $script:Ctl.Udp.Connect([string]$cfg.host, $port)
    [void]$script:Streams.Add($script:Ctl)
    Open-Stream $script:Ctl 'control'

    # Log in.
    $b = New-Packet $script:Ctl 0x80
    Set-Auth $b 0
    [Array]::Copy((Encode-Login ([string]$cfg.user)), 0, $b, 0x40, 16)
    [Array]::Copy((Encode-Login ([string]$cfg.password)), 0, $b, 0x50, 16)
    $nm = [System.Text.Encoding]::ASCII.GetBytes($script:ClientName)
    [Array]::Copy($nm, 0, $b, 0x60, [Math]::Min($nm.Length, 16))
    Send-Tracked $script:Ctl $b
    if (-not (Pump 5000 { $null -ne $script:LoginResp })) { throw 'The radio did not answer the login request.' }
    $lr = $script:LoginResp
    if ($lr[0x30] -eq 0xFF -and $lr[0x31] -eq 0xFF -and $lr[0x32] -eq 0xFF -and $lr[0x33] -eq 0xFE) {
        throw 'The radio rejected the user name or password.'
    }
    [Array]::Copy($lr, 0x1C, $script:Token, 0, 4)
    Send-Token 2

    if (-not (Pump 5000 { $null -ne $script:Caps })) { throw 'Logged in, but the radio did not send its description.' }
    $caps = $script:Caps
    $radioName = GetText $caps 0x52 32
    if ($cfg.civAddress -and ([string]$cfg.civAddress) -ne 'auto') { $script:CivAddr = [Convert]::ToInt32([string]$cfg.civAddress, 16) }
    else { $script:CivAddr = [int]$caps[0x94] }

    # The radio reports whether another program already holds it.
    [void](Pump 1500 { $null -ne $script:ConnInfo })
    if ($null -ne $script:ConnInfo) {
        $ci = $script:ConnInfo
        if ((Get32LE $ci 0x60) -ne 0) {
            $who = GetText $ci 0x64 16
            if ($who -ne $script:ClientName) {
                $ip = '{0}.{1}.{2}.{3}' -f $ci[0x84], $ci[0x85], $ci[0x86], $ci[0x87]
                throw "The radio's network connection is in use by '$who' ($ip). Close that program and try again."
            }
        }
    }

    # Ask for the CI-V stream. The sockets must exist first so the radio knows our ports.
    $script:Civ = New-Stream 'civ'
    $audio = New-Stream 'audio'      # reserved port only; no audio is exchanged
    $script:Status = $null
    $b = New-Packet $script:Ctl 0x90
    Set-Auth $b 3
    if (($caps[0x49] -eq 0x10 -and $caps[0x4A] -eq 0x80) -or ($caps[0x49] -eq 0x80 -and $caps[0x4A] -eq 0x10)) {
        [Array]::Copy($caps, 0x49, $b, 0x27, 9)      # radios identified by MAC address
    }
    else {
        [Array]::Copy($caps, 0x42, $b, 0x20, 16)     # radios identified by GUID
    }
    [Array]::Copy($caps, 0x52, $b, 0x40, 32)
    [Array]::Copy((Encode-Login ([string]$cfg.user)), 0, $b, 0x60, 16)
    $b[0x70] = 1; $b[0x71] = 1; $b[0x72] = 4; $b[0x73] = 4
    Put32BE $b 0x74 16000
    Put32BE $b 0x78 16000
    Put32BE $b 0x7C $script:Civ.LocalPort
    Put32BE $b 0x80 $audio.LocalPort
    Put32BE $b 0x84 150
    $b[0x88] = 1
    Send-Tracked $script:Ctl $b
    if (-not (Pump 5000 { $null -ne $script:Status })) { throw 'The radio did not answer the request to open the control stream.' }
    $stp = $script:Status
    if ($stp[0x30] -eq 0xFF -and $stp[0x31] -eq 0xFF -and $stp[0x32] -eq 0xFF -and $stp[0x33] -eq 0xFF) {
        throw 'The radio refused the control stream (it may still be held by another session; wait a minute and retry).'
    }
    $civPort = Get16BE $stp 0x42
    if ($civPort -eq 0) { throw 'The radio did not give a CI-V port.' }

    $script:Civ.Udp.Connect([string]$cfg.host, $civPort)
    [void]$script:Streams.Add($script:Civ)
    Open-Stream $script:Civ 'CI-V'
    Send-OpenClose $true
    [void](Pump 300 $null)
    return $radioName
}

function Disconnect-Radio {
    try {
        if ($script:Civ -and $script:Civ.Up) {
            Send-OpenClose $false
            [void](Pump 100 $null)
            Send-Control $script:Civ 5 0
            $script:Civ.Up = $false
        }
        if ($script:Ctl -and $script:Ctl.Up) {
            if ($null -ne $script:LoginResp) { Send-Token 1; [void](Pump 150 $null) }
            Send-Control $script:Ctl 5 0
            $script:Ctl.Up = $false
        }
    }
    catch { }
    foreach ($s in $script:Streams) { try { $s.Udp.Close() } catch { } }
}

# ---------------------------------------------------------------- CI-V
# Sends one CI-V command and waits for the radio's answer.
# Returns $null on timeout, else @{ Ok = bool; Data = bytes after the command }.
function Invoke-Civ([byte[]]$body, [int]$prefixLen) {
    $frame = New-Object byte[] ($body.Length + 5)
    $frame[0] = 0xFE; $frame[1] = 0xFE; $frame[2] = [byte]$script:CivAddr; $frame[3] = 0xE0
    [Array]::Copy($body, 0, $frame, 4, $body.Length)
    $frame[$frame.Length - 1] = 0xFD

    for ($try = 0; $try -lt 2; $try++) {
        $script:Frames.Clear()
        $script:Reply = $null
        $b = New-Packet $script:Civ (0x15 + $frame.Length)
        $b[0x10] = 0xC1
        Put16LE $b 0x11 $frame.Length
        Put16BE $b 0x13 $script:CivSeq
        $script:CivSeq = ($script:CivSeq + 1) -band 0xFFFF
        [Array]::Copy($frame, 0, $b, 0x15, $frame.Length)
        Send-Tracked $script:Civ $b

        $got = Pump 1200 {
            while ($script:Frames.Count -gt 0) {
                $f = $script:Frames[0]
                $script:Frames.RemoveAt(0)
                if ($f.Dst -ne 0xE0 -or $f.Src -ne $script:CivAddr) { continue }
                $bd = $f.Body
                if ($bd.Length -eq 1 -and $bd[0] -eq 0xFB) { $script:Reply = @{ Ok = $true; Data = (New-Object byte[] 0) }; return $true }
                if ($bd.Length -eq 1 -and $bd[0] -eq 0xFA) { $script:Reply = @{ Ok = $false; Data = (New-Object byte[] 0) }; return $true }
                if ($bd.Length -ge $prefixLen) {
                    $same = $true
                    for ($i = 0; $i -lt $prefixLen; $i++) { if ($bd[$i] -ne $body[$i]) { $same = $false; break } }
                    if ($same) {
                        $data = New-Object byte[] ($bd.Length - $prefixLen)
                        [Array]::Copy($bd, $prefixLen, $data, 0, $data.Length)
                        $script:Reply = @{ Ok = $true; Data = $data }
                        return $true
                    }
                }
            }
            return $false
        }
        if ($got) { return $script:Reply }
    }
    return $null
}

# Returns the value as hex text, or $null (with a reason in $script:Why).
function Read-Item($item) {
    $cmd = HexToBytes $item.Cmd
    $r = Invoke-Civ $cmd $cmd.Length
    if ($null -eq $r) { $script:Why = 'no answer'; return $null }
    if (-not $r.Ok) { $script:Why = 'radio rejected the command'; return $null }
    $hex = BytesToHex $r.Data
    if ($r.Data.Length -ne $item.Len -or $hex -notmatch $item.Pattern) { $script:Why = "unexpected value '$hex'"; return $null }
    return $hex
}
function Write-Item($item, [string]$hex) {
    $cmd = HexToBytes $item.Cmd
    $val = HexToBytes $hex
    $body = New-Object byte[] ($cmd.Length + $val.Length)
    [Array]::Copy($cmd, 0, $body, 0, $cmd.Length)
    [Array]::Copy($val, 0, $body, $cmd.Length, $val.Length)
    # prefix longer than any reply, so only the radio's OK / NG answers match
    $r = Invoke-Civ $body ($body.Length + 1)
    if ($null -eq $r) { $script:Why = 'no answer'; return $false }
    if (-not $r.Ok) { $script:Why = 'radio rejected the value'; return $false }
    return $true
}

function Format-Value($item, [string]$hex) {
    switch ($item.Kind) {
        'mode' {
            $modes = @{ '00' = 'LSB'; '01' = 'USB'; '02' = 'AM'; '03' = 'CW'; '04' = 'RTTY'; '05' = 'FM'; '07' = 'CW-R'; '08' = 'RTTY-R'; '12' = 'PSK'; '13' = 'PSK-R' }
            $m = $modes[$hex.Substring(0, 2)]
            $d = [int]$hex.Substring(2, 2)
            $data = 'DATA off'
            if ($d -gt 0) { $data = "DATA$d (-D$d)" }
            return ('{0}, {1}, FIL{2}' -f $m, $data, [int]$hex.Substring(4, 2))
        }
        'freq' {
            # 5 BCD bytes, least significant first
            $digits = ''
            for ($i = 4; $i -ge 0; $i--) { $digits += $hex.Substring($i * 2, 2) }
            return ('{0:N0} Hz' -f [long]$digits)
        }
        'level' { return ('{0}%  ({1}/255)' -f [int][Math]::Round([int]$hex * 100 / 255), [int]$hex) }
        'onoff' { if ($hex -eq '01') { return 'ON' } else { return 'OFF' } }
        'agc' { return @('', 'FAST', 'MID', 'SLOW')[[int]$hex] }
        'mod' { return @('MIC', 'ACC', 'MIC + ACC', 'USB', 'MIC + USB', 'LAN')[[int]$hex] }
        default { return $hex }
    }
}

# ---------------------------------------------------------------- commands
function Show-Help {
    Write-Host @'
IC-7610 presets over the LAN

  ic7610.ps1 status            show what the radio is set to now
  ic7610.ps1 save <name>       memorize the current settings (e.g. phone, ft8_lan, ft8_usb)
  ic7610.ps1 load <name>       put memorized settings back on the radio
  ic7610.ps1 load <name> -Freq also restore the memorized frequency

Presets are <name>.json files next to the script; login is in ic7610.config.json.
'@
}

function Read-All {
    $values = [ordered]@{}
    foreach ($item in $Items) {
        $v = Read-Item $item
        if ($null -eq $v) { Write-Host ('  {0,-24} ?  ({1})' -f $item.Label, $script:Why) -ForegroundColor Yellow }
        else {
            $values[$item.Key] = $v
            $note = ''
            if ($item.Menu) { $note = '   [menu item]' }
            Write-Host ('  {0,-24} {1}{2}' -f $item.Label, (Format-Value $item $v), $note)
        }
    }
    return $values
}

if ($Command -eq 'help') { Show-Help; exit 0 }
if ($Command -ne 'status' -and -not $Name) { Write-Host "Give a preset name, for example: ic7610.ps1 $Command phone" -ForegroundColor Red; exit 1 }
if ($Name -and $Name -notmatch '^[A-Za-z0-9_-]+$') { Write-Host 'Preset names may use letters, digits, - and _ only.' -ForegroundColor Red; exit 1 }
if (-not (Test-Path $Config)) {
    # First run: ask for the login details and remember them.
    Write-Host "No config file yet ($Config)."
    Write-Host "Enter the radio's network login (SET > Network on the radio)."
    $inHost = ([string](Read-Host 'Radio IP address')).Trim()
    $inUser = ([string](Read-Host 'Network user name')).Trim()
    $inPass = ([string](Read-Host 'Network password (shown as you type)')).Trim()
    if (-not $inHost -or -not $inUser -or -not $inPass) { Write-Host 'IP address, user name and password are all needed.' -ForegroundColor Red; exit 1 }
    $new = [ordered]@{ host = $inHost; controlPort = 50001; user = $inUser; password = $inPass; civAddress = 'auto'; writeMenuItems = $true }
    $new | ConvertTo-Json | Set-Content -Path $Config -Encoding ASCII
    Write-Host "Saved to $Config (the password is stored there as plain text)." -ForegroundColor Green
}
$cfg = Get-Content -Raw -Path $Config | ConvertFrom-Json
$presetFile = $null
if ($Name) { $presetFile = Join-Path $Here ($Name + '.json') }

$preset = $null
if ($Command -eq 'load') {
    if (-not (Test-Path $presetFile)) { Write-Host "No preset '$Name' yet. Set the radio up and run: ic7610.ps1 save $Name" -ForegroundColor Red; exit 1 }
    $preset = Get-Content -Raw -Path $presetFile | ConvertFrom-Json
}

$exit = 0
try {
    $radio = Connect-Radio $cfg
    Write-Host ('Connected to {0} at {1} (CI-V address {2:X2}h)' -f $radio, $cfg.host, $script:CivAddr)

    if ($Command -eq 'status') {
        [void](Read-All)
    }
    elseif ($Command -eq 'save') {
        $values = Read-All
        $out = [ordered]@{ preset = $Name; saved = (Get-Date).ToString('yyyy-MM-dd HH:mm:ss'); radio = $radio; settings = $values }
        $out | ConvertTo-Json -Depth 4 | Set-Content -Path $presetFile -Encoding ASCII
        Write-Host ("Saved {0} settings to {1}" -f $values.Count, $presetFile) -ForegroundColor Green
    }
    elseif ($Command -eq 'load') {
        Write-Host ("Loading preset '{0}' (saved {1})" -f $Name, $preset.saved)
        foreach ($item in $Items) {
            $want = $preset.settings.($item.Key)
            if (-not $want) { continue }
            $want = [string]$want
            if ($item.FreqOnly -and -not $Freq) { continue }
            if ($item.Menu -and -not $cfg.writeMenuItems) {
                Write-Host ('  {0,-24} skipped (writeMenuItems is off in the config)' -f $item.Label) -ForegroundColor DarkGray
                continue
            }
            if ($want -notmatch $item.Pattern) {
                Write-Host ('  {0,-24} skipped: bad value in preset file' -f $item.Label) -ForegroundColor Yellow; $exit = 1
                continue
            }
            $have = Read-Item $item
            if ($have -eq $want) { Write-Host ('  {0,-24} {1}' -f $item.Label, (Format-Value $item $want)); continue }
            if (-not (Write-Item $item $want)) {
                Write-Host ('  {0,-24} NOT set: {1}' -f $item.Label, $script:Why) -ForegroundColor Yellow; $exit = 1
                continue
            }
            $now = Read-Item $item
            if ($now -eq $want) { Write-Host ('  {0,-24} {1}   (changed)' -f $item.Label, (Format-Value $item $want)) -ForegroundColor Green }
            else { Write-Host ('  {0,-24} NOT set: radio still reports {1}' -f $item.Label, $now) -ForegroundColor Yellow; $exit = 1 }
        }
        if ($exit -eq 0) { Write-Host "Radio is set for '$Name'." -ForegroundColor Green }
        else { Write-Host 'Some settings could not be applied; see above.' -ForegroundColor Yellow }
    }
}
catch {
    Write-Host ('ERROR: ' + $_.Exception.Message) -ForegroundColor Red
    $exit = 1
}
finally {
    Disconnect-Radio
}
exit $exit
