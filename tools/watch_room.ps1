param(
    [string]$Url = 'http://127.0.0.1:28810/health',
    [switch]$Watch,
    [string]$SaveDir = ''
)

# Read-only viewer for the plugin's room/departure probe (build 2026-12-04.13+).
# It never changes game state; it only prints what the plugin already recorded.

function Show-Props($title, $props) {
    if (-not $props -or @($props).Count -eq 0) { return }
    Write-Host ("  {0,-12}: " -f $title) -NoNewline
    $parts = @()
    foreach ($p in @($props)) {
        $v = "$($p.v)"
        if ($v.Length -gt 40) { $v = $v.Substring(0, 40) + '...' }
        $parts += ("{0}={1}(n={2})" -f $p.k, $v, $p.n)
    }
    Write-Host ($parts -join '  ')
}

function Show-Health {
    try {
        $h = Invoke-RestMethod -Uri $Url -TimeoutSec 3
    } catch {
        Write-Host "[X] cannot reach $Url - game not running or plugin missing" -ForegroundColor Red
        return $null
    }

    $p = $h.lobby_probe
    $q = $h.qm_pin
    Write-Host ("build={0}  ready={1}  hooks: steam={2} quest={3} qm={4} probe={5}" -f `
        $h.build, $h.ready, $h.has_hook, $h.has_quest_hook, $h.has_qm_hooks, $p.installed)
    if (-not $p -or -not $p.installed) {
        Write-Host "[!] probe not installed: this DLL is older than 2026-12-04.13, restart the game" -ForegroundColor Yellow
        return $h
    }
    Write-Host ("scene={0} net_mode={1} fsm_slot={2} fsm_state={3} substate={4} quest={5} accepted_quest={6}" -f `
        $q.scene, $q.net_mode, $q.fsm_slot, $q.last_state, $q.last_substate, $p.room_trace[-1].quest, $q.accepted_quest)
    Write-Host ("lobby: err={0} joining={1} quest={2}   quest_match: active={3} joined={4} watch={5}" -f `
        $h.quest_join.lp_err, $h.quest_join.lp_joining, $h.quest_join.lp_quest, $q.active, $q.joined_lobby, $q.watch_cleanup)
    Write-Host ("calls: lobbyProp={0} searchProp={1} memberProp={2}   lobbyStateChange calls={3} total={4} hist={5}" -f `
        $p.lobby_calls, $p.search_calls, $p.member_calls, $p.sc_calls, $p.sc_total, ($p.sc_hist | ConvertTo-Json -Compress))
    Write-Host ("match loop: SearchLobby={0} IsSearchFinished={1} GetSearchResults={2}" -f `
        $p.search_lobby_calls, $p.is_finished_calls, $p.get_results_calls)
    Write-Host ("auto-ready: set={0} left={1} local_slot={2} reason={3}" -f `
        $p.ready_set, $p.auto_ready_left, $p.local_slot, $p.auto_ready_reason)
    if ($p.party_sc_hist) {
        Write-Host ("partyStateChange calls={0} total={1} hist={2}  (18 = endpoint message received)" -f `
            $p.party_sc_calls, $p.party_sc_total, ($p.party_sc_hist | ConvertTo-Json -Compress))
    }
    $msgs = @($p.party_msgs)
    if ($msgs.Count -gt 0) {
        Write-Host '  party state-change heads (64 bytes, first dword = type):'
        foreach ($m in ($msgs | Select-Object -Last 4)) {
            Write-Host ("    t={0,7} {1}" -f $m.t, $m.hex)
        }
    }
    $lsc = @($p.lobby_sc_samples)
    if ($lsc.Count -gt 0) {
        Write-Host '  lobby state-change heads (48 bytes, type field shows the switch case):'
        foreach ($m in ($lsc | Select-Object -Last 4)) {
            Write-Host ("    t={0,7} type={1} {2}" -f $m.t, $m.type, $m.hex)
        }
    }

    Show-Props 'lobbyProps' $p.lobby_props
    Show-Props 'searchProps' $p.search_props
    Show-Props 'memberProps' $p.member_props

    $rt = $h.ready_table
    if ($rt) {
        if ($rt.ok) {
            $slots = @()
            $i = 0
            foreach ($s in @($rt.slots)) {
                $slots += ("[{0}] ready={1} sb={2}" -f $i, $s.ready, $s.sb)
                $i++
            }
            Write-Host ("ready_table: {0}  {1}" -f $rt.ptr, ($slots -join '  '))
            Write-Host ("             hex={0}" -f $rt.hex)
        } else {
            Write-Host ("ready_table: unavailable ({0})" -f $rt.why)
        }
    }
    $lm = $h.lobby_members
    if ($lm) {
        if ($lm.ok) {
            Write-Host ("lobby_members: count={0} max={1} lock={2} join_err={3} joining={4}" -f `
                $lm.count, $lm.max, $lm.lock, $lm.join_err, $lm.joining)
            $i = 0
            foreach ($m in @($lm.members)) {
                Write-Host ("    [{0}] st={1} owner={2} {3}" -f $i, $m.st, $m.owner, ($m.k_member_platform_user_name))
                $i++
            }
        } else {
            Write-Host ("lobby_members: unavailable ({0})" -f $lm.why)
        }
    }

    $trace = @($p.room_trace)
    if ($trace.Count -gt 0) {
        Write-Host "  room_trace (oldest -> newest):"
        $take = $trace | Select-Object -Last 10
        foreach ($s in $take) {
            Write-Host ("    t={0,7} scene={1} net={2} fsm=[{3},{4},{5}] lp=[{6},{7},{8}] quest={9} ready=0x{10:X} rb={11} props={12} sc={13}" -f `
                $s.t, $s.scene, $s.net, $s.fsm[0], $s.fsm[1], $s.fsm[2], $s.lp[0], $s.lp[1], $s.lp[2], $s.quest, [int64]$s.ready, $s.rb, $s.props, $s.sc)
        }
    }
    return $h
}

if ($SaveDir) {
    if (-not (Test-Path $SaveDir)) { New-Item -ItemType Directory -Path $SaveDir | Out-Null }
}

if ($Watch) {
    $i = 0
    while ($true) {
        Clear-Host
        Write-Host ("[{0}] {1}" -f (Get-Date -Format 'HH:mm:ss'), $Url)
        $h = Show-Health
        if ($h -and $SaveDir) {
            $stamp = Get-Date -Format 'HHmmss'
            $h | ConvertTo-Json -Depth 8 | Out-File -Encoding utf8 (Join-Path $SaveDir "health_$stamp.json")
        }
        $i++
        Start-Sleep -Seconds 2
    }
} else {
    $h = Show-Health
    if ($h -and $SaveDir) {
        $h | ConvertTo-Json -Depth 8 | Out-File -Encoding utf8 (Join-Path $SaveDir ("health_{0}.json" -f (Get-Date -Format 'HHmmss')))
    }
}
