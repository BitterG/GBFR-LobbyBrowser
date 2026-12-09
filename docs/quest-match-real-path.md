# GBFR Quest-Match Real Entry Path, Ready/Depart Root Cause & C++ Bridge Spec

> Target binary: `granblue_fantasy_relink.exe` (x86-64, IDA imagebase `0x140000000`).  
> All RVAs below are `VA - 0x140000000`. All C++ hook/call resolutions **must** use the verified 1-match AOB signatures and RIP-relative math in [§6](#6-verified-unique-aob-signatures--rip-relative-resolutions) (never hardcoded imagebase addresses).

---

## 1. Executive Summary

Our previous Quest-Match pin-join (`plugin/gbfr_join_bridge.cpp` builds `.14`–`.28`) **did** successfully join the target PlayFab Lobby & Party network (`id_container` assigned our slot, `number_key10 == 3`, `number_key9 == 1`, `QuickMatchStateHost` reached State 10 with `fsm_result == 0` and set `gameMgr + 0x6C80C = 1`).

It failed to enter Ready / trigger Scene Departure (`scene 3 -> 4 -> 5 -> 6`) for **five compounding root causes**, all now proved from IDA decompilation and recorded `docs/traces/health_*.json` sessions:

1. **Bypassed the Quest Ready UI Flow (`0x08362AC1`)** — Calling `EnterQuickMatchFSM` (`sub_1403DB1A0`) directly from `HookedRunCallbacks` ran *only* `QuickMatchStateHost` (`MatchingImpl`), skipping the parent UI Behavior Tree flow **`0x08362AC1` (`137767617`)** opened by `ControllerHudQuestReady::OnConfirmPressed` (`sub_14265DD10`). Immediately after `QuickMatchStateHost` succeeded, the 3 real teammates inside `0x08362AC1` advanced into:
   - `ChangePartyJoinEnable` (`0x145987fc8`) → set `ReadyMgr` **bit 29** and waited for all 4 slots' bit 29,
   - `DecisionStartQuestOnMulti` (`0x14598a148`) → ran `MultiQuestPartyEntityContainer::syncStart` (`0x140B36700`, P2P packets `0xC`/`0xD` + **two `ReadyMgr` bit 5 barriers** + entity registration into `qword_147D28478`),
   - `QuestReadyStartQuest` (`0x14594da28`, `sub_141C25F00`) → `QuestFade` & scene departure (`3 -> 4 -> 5 -> 6`).  
   Because our client never opened `0x08362AC1`, our slot never ran `ChangePartyJoinEnable` (so all 3 peers froze with bit 29 set for ~73s in `health_224713`, `health_225639`, `health_230022`), never ran `MultiQuestPartyEntityContainer::syncStart`, and never called `QuestReadyStartQuest`.
2. **`ApplyAutoReadyForLocalSlot()` spammed the WRONG ReadyMgr bits (bit 13 = Abort Matching, bit 29 = Lobby-Lock Barrier)** — **Bit 0** is Ready (`QuestReadyIsReady` `0x141D64090`); **bit 13** is the `QuickMatchStateHost`/`Guest` **Cancel/Abort Matching** flag (`sub_143ACFD30`/`sub_143AD0010`/`sub_143AD03A0`). Writing `SetReadyFlag(readyMgr, 13, 1)` every 400 ms actively signalled a matchmaking abort, while writing `bit 29` out of band without `DecisionStartQuestOnMulti` left the client unable to handle the subsequent P2P `0xC`/`0xD` and `bit 5` barriers.
3. **Why manual Ready reverted to Unready ("进入准备后又变成未准备")** — When a guest sends a manual Ready toggle after `QuickMatchStateHost` finished outside `0x08362AC1` (or when host already locked / already sees `ReadyMgr[guestSlot].bit0 == 1` or quest state mismatch), the host handler `sub_140BC41C0` replies `result = 1` (reject), and the guest reply handler `sub_140BC4390` immediately clears local bit 0 (`sub_14075DBD0(ReadyMgr, localSlot, 0, 0)`).
4. **Premature `g_pinActive = false` & premature Config Key 17 restore** — Disarming `g_pinActive` as soon as `IsInPlayFabLobby()` turned true (end of `MatchingImpl` State 4, *before* States 5–9 and `QuickMatchStateHost` State 3) removed the `state == 3 && substate == 2` `err -> 15` guard and search-empty guard while the room was still matching, allowing fallback to random `FindLobbies` or State 4 (`CreateLobby` + Town reload). Likewise, restoring config key `17` (`netCtx + 0x270`) immediately after `state == 1 && substate == 2` left later `LobbyPlayFab` sites (`sub_14294CAD0`, `sub_143BD10F0`, `sub_143BD3780`) reading the server value instead of `0`.
5. **Missing `MatchingType = Open (0)` (`gameMgr + 0x1BEB8`) & `selectedQuestId` (`questMgr + 0x76C`) preconditions** — Default boot state sets `*(uint32_t*)(gameMgr + 0x1BEB8) = 1` (Closed/Offline, `sub_14039D380`). Without calling `GameMgr::SetMatchingParams` (`sub_14039F1A0`) with `matchingType = 0`, `IsRandomMatching` (`0x141D86560`) returns `false` (`3`) inside `0x08362AC1` and departs solo offline instead of calling `StartMatchingHost`.

**The Fix**: Do **not** call `sub_1403DB1A0` directly and **remove** `ApplyAutoReadyForLocalSlot()` completely. Instead:
1. `ClearQuest` (if needed) → `AcceptQuest(questMgr, targetQuestId)` → `GameMgr::SetMatchingParams(gameMgr, openParams)` (`matchingType = 0`).
2. Wait 1–2 frames for `ControllerHudQuestReady` (`*(hudCtrl + 0x188)`) to reach state `1` or `2`.
3. Arm the pin (`g_pinActive = true`) and invoke the game's real HUD Confirm handler **`ControllerHudQuestReady::OnConfirmPressed(&hudCtrl)` (`sub_14265DD10`)**, which runs the requirement check, populates `questMgr + 0x76C`, and opens the real UI flow **`0x08362AC1`**.
4. Keep `g_pinActive` and key `17 = 0` armed until `QuickMatchStateHost` exits (`postState == -1`), while letting HTTP `/join` return early once `IsInPlayFabLobby()` is true (so 2/4 rooms waiting for teammates do not hit the 25 s HTTP timeout). Once `QuickMatchStateHost` exits with `finalRes == 0`, UI flow `0x08362AC1` automatically drives `ChangePartyJoinEnable` → `DecisionStartQuestOnMulti` (`MultiQuestPartyEntityContainer::syncStart`) → `QuestReadyStartQuest` → Scene Departure.

---

## 2. True Quest-Match Entry Path (Quest Counter → Town HUD → UI Flow `0x08362AC1`)

### 2.1 How the Real Game Starts Quest-Match Matchmaking

Verified from `QuestCounterOrderQuest` (`0x141C21050`), `sub_1431C8ED0` (Quest Counter Online/Open menu), `ControllerHudQuestReady` (`0x145b26228`), and real normal match trace `docs/traces/health_224516.json`:

1. **Quest Counter (`QuestCounterOrderQuest`, `0x141C21050`, vtable `0x14594c018`)**:
   - Reads `selectedQuestId = *(uint32_t*)(questMgr + 0x76C)` (`+1900`).
   - Calls `AcceptQuest(questMgr, questId)` (`0x1407A48A0`), which via `sub_1407A4960` writes **both**:
     - `*(uint32_t*)(questMgr + 0x64C)` (`+1612`) = `questId`
     - `*(uint32_t*)(qword_147D596D0 + 0xDC8)` (`+3528`) = `questId`
   - Calls `GameMgr::SetMatchingParams(gameMgr, &params)` (`0x14039F1A0`, also called from `sub_1431C8ED0`), writing the 24-byte match settings struct at `gameMgr + 0x1BEB8` (`+114360`):
     - `+0x1BEB8` (`u32`): `matchingType` — **`0` = Open Matchmaking**, **`1` = Closed / Solo / Party-Only** (verified by `IsRandomMatching` `0x141D86560`: returns `2` (BT true) iff `*(u32*)(gameMgr + 0x1BEB8) == 0` and party size `< 4`; default on load in `sub_14039D380` is `1`).
     - `+0x1BEBC` (`u32`): `regionMode` (`0` = same region, `1` = any region).
     - `+0x1BEC0` (`u32`): `powerAdjust`.
     - `+0x1BEC4` (`u32`): `fillSupport` / misc.
     - `+0x1BEC8` (`u64`): extra settings copied from `qword_147D2AD10` (setting hash `1091162046`).
   - Closes Quest Counter; player returns to Town (`scene == 3`, `netMode == 0` if not yet online).
   - Trace proof (`docs/traces/health_224516.json`):
     - `t=21061171`: `scene=3 net=0 fsm=[-1,-1,-1] quest=4240129 ready=0` (quest accepted; no FSM yet).
     - `t=21070328`: `scene=3 net=1 fsm=[0,0,-1] quest=4240129 ready=0` (9 s later, player pressed Confirm on Quest Ready HUD → `0x08362AC1` opened → `StartMatchingHost` started `QuickMatchStateHost`!).

2. **Town Quest Ready HUD (`ControllerHudQuestReady`, vtable `0x145b26228`)**:
   - Located inside UI view hash **`0xF2E1E364`** (`4074890084`, looked up via `UiFsmMgr::FindViewByHash` `sub_140AA2D40(qword_147D29108, &outView, 0xF2E1E364)`), component type hash **`0x0714F5A1`** (`118814113`, returned by `vtable[2]` / `sub_14265B280`).
   - Every frame, `ControllerHudQuestReady::Update` (`0x14265B560`) checks `(*(questMgr + 0x64E) & 0xF0) != 0 && (*(qword_147D596D0 + 0xDC8) & 0xF00000) != 0`. If true and `*(hudCtrl + 0x188)` (`+392`) is neither `1` nor `2`, it calls `sub_140C33840(hudCtrl, 0)`, which synchronously sets **`*(uint32_t*)(hudCtrl + 0x188) = 1`** on the very next frame after `AcceptQuest`.
   - When the player presses Confirm/Ready on the HUD, delegate `off_145B26728[0]` = **`ControllerHudQuestReady::OnConfirmPressed` (`0x14265DD10`)** runs:
     - Signature: `void __fastcall OnConfirmPressed(void** ppHudCtrl)` (`rcx` points to a `void*` holding `hudCtrl`!).
     - Early-return guards:
       1. `sub_140C29B30(0x76634DBA)` (blocking UI overlay active) `!= 0`
       2. `*(uint32_t*)(*qword_147CEB788) > 1` (cutscene/lock state)
       3. `(*(uint8_t*)(*qword_14712BEC8 + 0x1A) & 1) != 0` (input locked)
       4. `(uint32_t)(*(int32_t*)(hudCtrl + 0x188) - 1) > 1` (HUD must be in state `1` or `2`)
     - If UI flow **`0x08362AC1`** is *already* open in `qword_147D28E10`, posts toggle/cancel event `-1409116056` to `qword_147D29108` and returns.
     - Otherwise:
       1. Runs `sub_1407A5000(&acceptedQuestId, &errTree)` and writes requirement-check status (`0` = OK, `1` = requirements not met) into `*(uint32_t*)(questMgr + 0xA38)` (`+2616`, read by `QuestReadyIsMeetStartRequirements` `0x141D5B1F0`).
       2. Calls `sub_1407A42E0(questMgr, acceptedQuestId, &span)` (writes **`*(uint32_t*)(questMgr + 0x76C) = acceptedQuestId`**, required by `IsSelectedQuestMulti` `0x141D746C0`!) and `sub_1403F78C0(qword_147D4E918, &span, 0)`.
       3. Calls **`UiFlowMgr::OpenFlow(qword_147D28E10, 0x08362AC1, &emptyCb, 0, &nullSp, 0)`** (`0x14076D0A0`).

### 2.2 Complete Post-Confirm State Machine Inside UI Flow `0x08362AC1`

Once `0x08362AC1` (`137767617`) is opened (`IsQuestReadyFlowOpen` `0x143289F00` returns `true`), the game's UI Behavior Tree executes the full 5-stage pipeline natively:

```
ControllerHudQuestReady::OnConfirmPressed (0x14265DD10)
  └─ UiFlowMgr::OpenFlow(qword_147D28E10, 0x08362AC1, ...)
       ├─ Conditions: QuestReadyIsMeetStartRequirements (questMgr+0xA38 == 0)
       │              IsSelectedQuestMulti (questMgr+0x76C & 0xF00000 == 0x400000)
       │              IsRandomMatching (gameMgr+0x1BEB8 == 0 && party < 4)
       │
       ├─ [Stage 1] StartMatchingHost (0x145978288 -> sub_141CADD80 -> sub_1403DB1A0)
       │    └─ Creates QuickMatchStateHost (0x14621bf40) in *(gameMgr+0x6CD68)
       │       - State 0 (sub_142A38FF0): transitions netMode -> 3 (Online)
       │       - State 1 (sub_142A39330): sets ReadyMgr bit 0, calls JoinLobby::startMatching (sub_142A3DDD0)
       │         └─ MatchingImpl (0x142957010, joinLobby+0x1D0, when config key 17 == 0):
       │            - State 0 -> 2 (SearchLobby) -> 4 (LobbyPlayFab::JoinLobby 0x143BC7AB0)
       │            - State 5 (LobbyPlayFabMatching::sub_1445CDF20(1): waits number_key10 == 3 or 7)
       │            - State 6 (waits 40s for number_key9 == 1 AND Party P2P sub_140262370 == 0)
       │            - State 7 -> 8 (sets joinLobby+0x1D8 = err, +0x1DC = 0) -> 9
       │       - State 1 sub 4 (sub_142A3DBE0): calls sub_1403A8390(gameMgr) -> sets gameMgr+0x6CD5C (expected party size)
       │       - State 3 (sub_142A39F40): err==0 or err==14 (sets gameMgr+0x6CE39=1) -> State 10
       │         (if err!=0,14,15 && !inLobby -> State 4 CreateLobby + Town reload!
       │          if err==15 && inLobby -> State 5 LeaveLobby -> State 10!)
       │       - State 10 (sub_142A3D360): sets fsm+0x08 = 0(ok)/1(err)/2(cancel), fsm+0x10 = -1
       │    └─ sub_142184380 (0x142188446): sees fsm+0x10 == -1, writes gameMgr+0x6C80C = 1(ok)/3(err)/2(cancel)
       │
       ├─ [Stage 2] CheckMatchingResult (0x1459bd518 -> sub_141D87330)
       │    └─ Polls *(gameMgr + 0x6C80C) == 1 (success)
       │
       ├─ [Stage 3] ChangePartyJoinEnable (0x145987fc8 -> sub_141CE19B0)
       │    ├─ Host (sub_141CE2090): locks lobby (sub_140AF67D0(..., 0)), sets ReadyMgr bit 29 = 1,
       │    │                        waits sub_14075D990(ReadyMgr, 29, 1) (ALL members!)
       │    ├─ Guest (sub_141CE2820): sets ReadyMgr bit 29 = 1,
       │    │                         waits sub_14075D990(ReadyMgr, 29, 1) (ALL members!)
       │    └─ Exit (sub_141CE1D10): clears bits 29 & 30 on all slots, fires UI event 0xD40BE986 (-737411962)
       │
       ├─ [Stage 4] DecisionStartQuestOnMulti (0x14598a148 -> sub_141CE83F0 / sub_141CE8170 / sub_141CE8450)
       │    ├─ Pre-check: verifies gameMgr+0x6C80C == 1 (or +0x6C848), sends packet 0x5A00000002 (sub_140384170)
       │    ├─ MultiQuestPartyEntityContainer::syncStart (0x140B36700, 9 states 0..8):
       │    │    - State 0 (sub_140B32E20): clears ReadyMgr bit 5; host -> State 1, guest -> State 2
       │    │    - State 1 Host (sub_140B33040): broadcasts PlayFab Party P2P packets 0xC00000003 (72 B, slot/entity IDs)
       │    │                                  and 0xD00000003 (496 B, 4-player loadouts/stats) -> State 4
       │    │    - State 2/3 Guest (sub_140B35A00 / sub_140B35B70): waits for 0xC and 0xD packets -> State 4
       │    │    - State 4 (sub_140B35D00 / sub_140B35D30): sets ReadyMgr bit 5 = 1, waits ALL bit 5 -> State 5
       │    │    - State 5 (sub_140B35F30 / sub_140B36350): spawns/loads all synced party entities -> State 6
       │    │    - State 6 (sub_140B35D00 / sub_140B364D0): sets ReadyMgr bit 5 = 1, waits ALL bit 5 -> State 7/8
       │    └─ Exit (sub_141CE8450): checks sub_1403A8510() == *(gameMgr+0x6CD5C), registers party entities into
       │       qword_147D28478 (sub_1402E9640 / sub_1402EA300), sets gameMgr+0x6C854 = 3, gameMgr+0x6CD4A = 1
       │
       └─ [Stage 5] QuestReadyStartQuest (0x14594da28 -> sub_141C25F00)
            └─ Mode 0: calls sub_140641B50(qword_147D596D0) (quest stage load)
               Mode 1: triggers "QuestFade" -> scene transitions 3 -> 4 -> 5 -> 6!
```

*Note*: `QuickMatchStateHost` states 4, 6, and 9 (`sub_142A3A430`, `sub_142A3B2E0`, `sub_142A3CB20`) explicitly preserve UI flows `0x08362AC1` and `0xA8CE2C91` (`*(_QWORD*)buf = 0xA8CE2C9108362AC1ULL; sub_14076E550(...)`) when closing other menus, confirming `0x08362AC1` is the canonical parent UI flow of `QuickMatchStateHost`.

---

## 3. Detailed Root-Cause Proof & Live Trace Evidence

### 3.1 `ReadyMgr` (`qword_147131DE8`) Bit Semantics (Verified from `word_1459B45EC` & All 47 Callers)

`ReadyMgr` stores four 64-bit bitmasks at `+0x08`, `+0x10`, `+0x18`, `+0x20` (slots `0..3`), plus aggregate bytes at `+0x28..+0x2F`. `SetNetworkSyncFlag` (`0x141C24700`) / `IsSyncFlag` (`0x141D6D5E0`) index table `word_1459B45EC` = `[0, 12, 13, 14, 29, 30, 32, 34, 38, 39]`:

| Bit | Byte / Mask in 8-byte slot | True Meaning | Verified Writers / Readers |
|---:|---|---|---|
| **0** | byte `+0`, `0x01` | **Quest Ready / Standby** | `QuestReadyIsReady` (`0x141D64090`), `QuestReadyLeaveCheck` (`0x141C27AF0`), `QuestReadyCancelReady` (`0x141D0F780`), `ClearQuest` (`0x1407947D0`), `sub_140BC41C0`/`4390`, `QuickMatchStateHost` State 1 (`sub_142A39330`) |
| **5** | byte `+0`, `0x20` | **`MultiQuestPartyEntityContainer::SyncState` barrier (×2)** | `sub_140B32E20` (clear), `sub_140B35D00` (set), `sub_140B35D30` & `sub_140B364D0` (all-members wait) |
| **12** | byte `+1`, `0x10` | `QuickMatchStateHost` State 8 guest-retry barrier | `sub_142A39330`, `sub_142A3C760` |
| **13** | byte `+1`, `0x20` | **`QuickMatch` Cancel / Abort Matching flag** (**NOT Ready!**) | Cleared in `QuickMatchStateHost::Init` (`0x142A38EC0`) & `Guest::Init` (`0x142A3F080`); set in `sub_143AD03A0`; polled in `sub_143ACFD30`/`sub_143AD0010` |
| **14** | byte `+1`, `0x40` | `QuickMatchStateHost` State 1 already-in-lobby barrier | `sub_142A39330` |
| **29** | byte `+3`, `0x20` | **`ChangePartyJoinEnable` post-match lobby-lock barrier** | Set in `sub_141CE2090` (host) & `sub_141CE2820` (guest); all-members wait `sub_14075D990(..., 29, 1)`; cleared in `sub_141CE1D10` |
| **30** | byte `+3`, `0x40` | `ChangePartyJoinEnable` abort barrier | `sub_141CE2090`, `sub_141CE2820`, `sub_141CE1D10` |

### 3.2 Smoking-Gun Trace Proof (`docs/traces/health_*.json`)

In three separate pin-join captures across builds `.25`, `.26`, and `.27` (`health_224713.json`, `health_225639.json`, `health_230022.json`), `MatchingImpl` and `QuickMatchStateHost` **succeeded 100%** (`fsm_result=0`, `lobby_err=0`, `number_key10='3'`, `number_key9='1'`, all 4 players in `id_container` and `member_props`):

- **`health_224713.json`** (our local slot = 3 in `id_container`: `4 0:25443C55B7F04AB3:1 1:B0C00E65D232A7D4:2 2:FDC63C5A2F29BD2:3 3:F7636...`):
  - `t=21187781`: `fsm=[-1,-1,-1] bits=[[0], [29], [], []]`
  - `t=21187984`: `fsm=[-1,-1,-1] bits=[[0], [29], [29], []]`
  - `t=21188390`: `fsm=[-1,-1,-1] bits=[[0, 29], [29], [29], []]` → **Slots 0, 1, 2 all set bit 29; only our slot 3 stayed empty.**
- **`health_225639.json`** (our local slot = 3):
  - `t=21667671`: `fsm=[-1,-1,-1] bits=[[0, 29], [29], [29], []]` → **All 3 peers waited 73 seconds (`21667671` → `21740718`) in `ChangePartyJoinEnable` until disconnect.**
- **`health_230022.json`** (our local slot = 2):
  - `t=21913593`: `fsm=[-1,-1,-1] bits=[[0, 29], [29], [], [29]]` → **Slots 0, 1, 3 all set bit 29; only our slot 2 stayed empty.**

### 3.3 `number_key10`, `FakeLobbyInfo` (`0x158` bytes), and Config Key 17 Audit

1. **`number_key10` is NOT player count**: Verified in `LobbyPlayFabMatching` (`0x146255c98`: `sub_1445CC630`, `sub_1445CEEC0`, `sub_1445CE660`). It is the matchmaking state enum: `1`=joining, `2`=host recruiting, `3`=4/4 matched (all 4 slots assigned in `id_container`), `4`=guest done, `5`=host post-update done, `6`=cancelled (`err=15`), `7`=host recruiting timeout depart with `<4` (`err=13`, promoted to `14` if fill-support allowed), `8`/`9`=error (`err=12`).
2. **`FakeLobbyInfo` (`0x158` = 344 bytes) is sufficient and memory-safe**:
   - Verified in `MatchingImpl` State 4 (`0x142953C90`): the **only** fields read from the candidate struct are `+0x78` (`std::string lobbyId`, copied to `req+0x00` & `matchingImpl+0xD0`) and `+0xC8` (`std::string connectionString`, copied to `req+0x20`). `req+0x61 = 1` (`isQuestMatch`) and `req+0x64 = *(matchingImpl + 0x5C)` (`questId`). The candidate is then immediately destroyed.
   - Verified in copy-assign `sub_14039F780` and dtor `sub_14038EC80`: all 8 `std::string` members live at `+0x08, +0x28, +0x78, +0xA8, +0xC8, +0xF0, +0x110, +0x130` (exact match to `FakeLobbyInfo` in `plugin/gbfr_join_bridge.cpp`). Because `MatchingImpl` State 2 deep-copies via `sub_14039F780` into game-heap memory, our static backing buffers are never freed by the game allocator.
3. **Config Key 17 (`netCtx + 0x270`, bucket hash `0x5EC798990C03A2B8`)**:
   - Checked in **10 sites**: `sub_140256FB0`, `sub_140AF6CA0`, `sub_140B6AF30`, `sub_14294CAD0` (`LobbyPlayFab` ctor), `sub_142A3DDD0` (`JoinLobby::startMatching`), `sub_143BD10F0` (`OnJoinLobbyCompleted`), `sub_143BD3780` (`OnLobbyUpdated`), `sub_143BD7240`, `sub_143BD72D0`, `sub_143BD79D0`.
   - `key 17 == 0` selects `MatchingImpl` + `LobbyPlayFabMatching` (FindLobbies + JoinLobby + `number_key10`). `key 17 > 0` selects `QuickMatchingImpl` + `LobbyPlayFabQuickMatching` (`CreateMatchmakingTicket` and skips `number_key10` in `sub_143BD10F0`/`sub_143BD3780`).
   - Therefore, whenever key 17 is forced to `0` for a pinned join, it **must remain `0` until `QuickMatchStateHost` exits (`postState == -1`)** (or `fsm` clears), and only then be restored — never restored at the end of the `state == 1 && substate == 2` tick!

---

## 4. Peer Name Mapping for Latency Overlay (Confirmed)

Verified across all 6 call sites of `PFLobbyGetMemberProperty` (`0x144A660A0`) — `0x143BD2C37/C6F/CA8` in `sub_143BD2B90` (`PFLobbyMemberAddedStateChange`) and `0x143BD3A01/A77/AF1` in `sub_143BD3780` (`PFLobbyUpdatedStateChange`) — plus `sub_14255EC70` (`PartyEndpointCreated`) and `sub_143BD8320`:

- Signature: `HRESULT PFLobbyGetMemberProperty(PFLobbyHandle lobby /*rcx*/, const PFEntityKey* member /*rdx*/, const char* key /*r8*/, const char** value /*r9*/)`
- `PFEntityKey`: `struct PFEntityKey { const char* id; /*+0x00*/ const char* type; /*+0x08*/ };`
- `member->id` is the exact null-terminated ASCII PlayFab entity ID string returned by `PartyEndpointGetEntityId`, safe to use as the map key for `member_platform_user_name` and `member_platform`.

---

## 5. Key Structs & Global Offsets (Relative to Game Objects)

| Global / Object | IDA VA (`0x140000000`) | Key Offsets |
|---|---:|---|
| `g_ppGameMgr` (`qword_147D4E908`) | `0x147D4E908` | `+0x1BEB8` (24 B `MatchParam24`: `u32 matchingType` `0=Open, 1=Closed`, `u32 region`, `u32 powerAdjust`, `u32 fillSupport`, `u64 extra`), `+0x6C80C` (`u32 qmResult`: `0=none, 1=ok, 2=cancel, 3=err`), `+0x6C810` (`u64 cooldownMs`), `+0x6C824` (`u32 netOp`), `+0x6C848` (`u8`), `+0x6CD49` (`u8 fixDeparture`), `+0x6CD5C` (`u32 expectedPartyCount`), `+0x6CD68` (`void** fsmSlot`) |
| `g_ppQuestMgr` (`qword_147D4E8E0`) | `0x147D4E8E0` | `+0x64C` (`u32 acceptedQuestId`), `+0x76C` (`u32 selectedQuestId`), `+0xA38` (`u32 reqCheckFailed`: `0=OK, 1=fail`), `+0xC41` (`u8 matchingWarningFlag`) |
| `g_ppUiFsmMgr` (`qword_147D29108`) | `0x147D29108` | Passed as `rcx` to `UiFsmMgr::FindViewByHash(mgr, &outView, hash)` (`0x140AA2D40`); `+0x108` (`u32 pendingEventHash`), `+0x1D4` (`u8 hasEvent`) |
| `g_ppUiFlowMgr` (`qword_147D28E10`) | `0x147D28E10` | Active flow list `[+0x40..+0x48]` (32-byte entries, `*(entry+0x18)` → flow obj, `*(flow+0x148) == flowHash`, `*(flow+0x110) == 1` active); pending queue `[+0xD8..+0xE0]` (72-byte entries, `*(u32*)e == 1 && *(u32*)(e+4) == flowHash`). Checked directly by `IsQuestReadyFlowOpen` (`0x143289F00`). |
| `g_ppReadyMgr` (`qword_147131DE8`) | `0x147131DE8` | `+0x08/+0x10/+0x18/+0x20` (`u64` bitmask for slots `0..3`) |
| `g_ppNetworkCtx` (`qword_147D596B0`) | `0x147D596B0` | `+0x04` (`i32 netMode`, `3=Online`), `+0x270` (`uintptr_t` config list head, node `+0x10`=`u8 key`, `+0x18`=`i64 val`) |
| `ControllerHudQuestReady` instance | Found dynamically | Inside view `0xF2E1E364` (`view+0x18..+0x20` array of 16-byte `{comp*, ...}` pairs); match `comp->vtable[2](comp, &hash)` where `hash == 0x0714F5A1` (`118814113`). State `*(int32_t*)(hudCtrl + 0x188)`: `0=closed, 1=opening, 2=open, 3=closing`. |
| `QuickMatchStateHost` instance | `*(*(gameMgr+0x6CD68))` | `+0x08` (`i32 finalResult`: `0=ok, 1=err, 2=cancel`), `+0x10` (`i32 state`: `-1=done`), `+0x34` (`i32 lastErr`) |

---

## 6. Verified Unique AOB Signatures & RIP-Relative Resolutions

Every pattern below was verified against the full `.text` segment (`0x140001000..0x144B00000`) in IDA and has **exactly 1 unique match**. Format: `??` = wildcard byte; RIP target = `matchAddr + nextOff + *(int32_t*)(matchAddr + dispOff)`.

### 6.1 `ControllerHudQuestReady::OnConfirmPressed` (`0x14265DD10`, RVA `0x265DD10`)
- **Signature**: `void __fastcall OnConfirmPressed(void** ppHudCtrl)`
- **AOB (42 bytes)**:
  ```
  55 41 56 56 57 53 48 81 EC C0 00 00 00 48 8D AC 24 80 00 00 00 48 C7 45 38 FE FF FF FF 48 8B 31 B9 BA 4D 63 76 E8 ?? ?? ?? ??
  ```
- **Function address**: `matchAddr`
- **Optional diagnostic globals extracted from `matchAddr`**:
  - `sub_140C29B30` (`IsBlockingOverlayOpen`): `dispOff = +0x26`, `nextOff = +0x2A` → `0x140C29B30`
  - `qword_147CEB788` (cutscene/block state ptr): `dispOff = +0x35`, `nextOff = +0x39` → `0x147CEB788`
  - `qword_14712BEC8` (input-lock bitfield ptr): `dispOff = +0x45`, `nextOff = +0x49` → `0x14712BEC8`

### 6.2 `UiFsmMgr::FindViewByHash` (`0x140AA2D40`, RVA `0xAA2D40`) & `g_ppUiFsmMgr` (`qword_147D29108`)
- **Extracted from `QuestReadyHudOK` (`0x141CDF3C0`, RVA `0x1CDF3C0`)**:
- **AOB (35 bytes)**:
  ```
  41 56 56 57 53 48 83 EC 38 48 8B 35 ?? ?? ?? ?? 48 8D 54 24 30 48 89 F1 41 B8 64 E3 E1 F2 E8 ?? ?? ?? ??
  ```
- **RIP extractions**:
  - `g_ppUiFsmMgr` (`qword_147D29108`): `dispOff = +0x0C`, `nextOff = +0x10` → `0x147D29108`
  - `g_fnFindViewByHash` (`sub_140AA2D40`): `dispOff = +0x1F`, `nextOff = +0x23` → `0x140AA2D40`
- **Signature**: `void __fastcall FindViewByHash(void* uiFsmMgr, void** outViewPtr, uint32_t viewHash)`

### 6.3 `IsQuestReadyFlowOpen` (`0x143289F00`, RVA `0x3289F00`) & `g_ppUiFlowMgr` (`qword_147D28E10`)
- **Signature**: `bool __cdecl IsQuestReadyFlowOpen()` (zero args; checks active + pending `0x08362AC1` in `qword_147D28E10`)
- **AOB (47 bytes)**:
  ```
  48 8B 05 ?? ?? ?? ?? 48 8B 48 40 48 8B 50 48 48 39 D1 74 26 ?? ?? ?? ?? ?? ?? ?? ?? ?? ?? ?? ?? 4C 8B 41 18 41 81 B8 48 01 00 00 C1 2A 36 08
  ```
- **Function address**: `matchAddr`
- **RIP extraction**:
  - `g_ppUiFlowMgr` (`qword_147D28E10`): `dispOff = +0x03`, `nextOff = +0x07` → `0x147D28E10`

### 6.4 `GameMgr::SetMatchingParams` (`0x14039F1A0`, RVA `0x39F1A0`)
- **Signature**: `void __fastcall SetMatchingParams(void* gameMgr, const void* params24)`
- **AOB (50 bytes)**:
  ```
  55 41 57 41 56 41 55 41 54 56 57 53 48 83 EC 68 48 8D 6C 24 60 48 C7 45 00 FE FF FF FF 48 89 D0 49 89 CC 8B 99 B8 BE 01 00 48 8B 52 10 48 89 91 C8 BE 01 00
  ```
- **Function address**: `matchAddr`

### 6.5 Reference Only: `UiFlowMgr::OpenFlow` (`0x14076D0A0`, RVA `0x76D0A0`) & `off_146163BE8`
*(Not needed when calling `OnConfirmPressed` above, documented for reference / diagnostics)*
- **AOB at `0x14265E1F5` inside `OnConfirmPressed` (61 bytes)**:
  ```
  48 8B 0D ?? ?? ?? ?? 48 C7 45 F8 00 00 00 00 48 8D 05 ?? ?? ?? ?? 48 89 45 D0 48 89 45 08 48 8D 45 F8 48 89 44 24 20 C6 44 24 28 00 4C 8D 45 08 BA C1 2A 36 08 45 31 C9 E8 ?? ?? ?? ??
  ```
- **RIP extractions**: `qword_147D28E10` (`+0x03/+0x07`), `off_146163BE8` (`+0x12/+0x16`), `sub_14076D0A0` (`+0x39/+0x3D`).

---

## 7. Exact C++ Implementation Spec for `plugin/gbfr_join_bridge.cpp`

### 7.1 What to REMOVE (Harmful Legacy Hacks)
1. **Delete `ApplyAutoReadyForLocalSlot()` and its call in `HookedRunCallbacks()`** — Never write `ReadyMgr` bit 29 or bit 13 manually. Let `0x08362AC1` (`ChangePartyJoinEnable` and `MultiQuestPartyEntityContainer::SyncState`) drive bits 29 and 5 natively.
2. **Stop calling `g_fnEnterQuickMatchFSM(gameMgr)` (`sub_1403DB1A0`) directly** from `/join` dispatch. `0x08362AC1` (`StartMatchingHost`) calls it for us inside the real UI Behavior Tree.
3. **Do NOT disarm `g_pinActive` when `IsInPlayFabLobby()` turns true** and **do NOT restore config key `17` at the end of `state == 1 && substate == 2`**.
4. **Update `CleanupAbortedQuestMatch()`** to only clear quest + restore `prevMatchingParams` when an aborted pin finishes with `!IsInPlayFabLobby()` (and do not touch bit 13/31 while `0x08362AC1` is still closing).

### 7.2 Helper: Locate Live `ControllerHudQuestReady*` (Main Thread Only)
```cpp
void* FindHudQuestReadyController() {
    if (!g_ppUiFsmMgr || !g_fnFindViewByHash || !IsReadableRange(g_ppUiFsmMgr, sizeof(uintptr_t)))
        return nullptr;
    void* uiFsmMgr = *reinterpret_cast<void**>(g_ppUiFsmMgr);
    if (!uiFsmMgr || !IsReadableRange(uiFsmMgr, 0x220))
        return nullptr;

    void* view = nullptr;
    g_fnFindViewByHash(uiFsmMgr, &view, 0xF2E1E364u); // HudQuestReady view
    if (!view || !IsReadableRange(view, 0x28))
        return nullptr;

    uintptr_t begin = *reinterpret_cast<const uintptr_t*>(reinterpret_cast<const uint8_t*>(view) + 0x18);
    uintptr_t end   = *reinterpret_cast<const uintptr_t*>(reinterpret_cast<const uint8_t*>(view) + 0x20);
    if (!begin || end <= begin || (end - begin) > 0x2000 || ((end - begin) & 0xF) != 0)
        return nullptr;

    for (uintptr_t it = begin; it < end; it += 16) {
        if (!IsReadableRange(reinterpret_cast<const void*>(it), sizeof(void*))) break;
        void* comp = *reinterpret_cast<void* const*>(it);
        if (!comp || !IsReadableRange(comp, 0x190)) continue;
        uintptr_t vtbl = *reinterpret_cast<const uintptr_t*>(comp);
        if (!vtbl || !IsReadableRange(reinterpret_cast<const void*>(vtbl + 0x10), sizeof(void*))) continue;
        using FnGetTypeHash = uint32_t*(__fastcall*)(void*, uint32_t*);
        auto fnGetHash = reinterpret_cast<FnGetTypeHash>(
            *reinterpret_cast<const uintptr_t*>(vtbl + 0x10));
        uint32_t typeHash = 0;
        if (fnGetHash) {
            fnGetHash(comp, &typeHash);
            if (typeHash == 0x0714F5A1u) { // ControllerHudQuestReady
                return comp;
            }
        }
    }
    return nullptr;
}
```

### 7.3 Preconditions (`CheckQuestMatchPreconditions`)
In addition to existing checks (`scene == 3`, not in PlayFab lobby, `joinLobby` idle, `*fsmSlot == 0`, `gameMgr+0x6C80C != 1`, `gameMgr+0x6C824 == 0`, `gameMgr+0x6C848 == 0`, modal dialog not busy):
1. All 4 new symbols resolved (`g_fnHudQuestReadyConfirm`, `g_fnFindViewByHash`, `g_ppUiFsmMgr`, `g_fnIsQuestReadyFlowOpen`, `g_fnSetMatchingParams`).
2. `!g_fnIsQuestReadyFlowOpen()` (if `0x08362AC1` is already open, return HTTP `409 quest_match_active`).
3. `FindHudQuestReadyController() != nullptr` (if absent, return HTTP `409 hud_unavailable`).
4. Optional fast pre-check of the 3 non-HUD guards in `OnConfirmPressed`:
   - `g_fnIsBlockingOverlayOpen(0x76634DBA) == 0`
   - `*(*g_ppCutsceneBlock) <= 1`
   - `(*(*g_ppInputLock + 0x1A) & 1) == 0`  
   (If blocked, return HTTP `409 dialog_or_party_busy` immediately.)

### 7.4 Two-Tick Main-Thread Dispatch & Full Pin Lifecycle

Separate **HTTP completion** (`g_pinHttpSignaled`) from **pin hook lifetime** (`g_pinActive`):

1. **Stage A — Prepare Quest & Open Matchmaking (Tick 0 in `HookedRunCallbacks`)**:
   - Guard all pointer reads with `IsReadableRange`.
   - `PopulateFakeLobbyInfo(lobbyId, connStr, questId)`.
   - Save 24 bytes from `gameMgr + 0x1BEB8` into `g_savedMatchParams` (`g_hasSavedMatchParams = true`).
   - Copy into `uint8_t openParams[24]`, set `*(uint32_t*)(openParams + 0) = 0` (**Open Matchmaking**), call **`g_fnSetMatchingParams(gameMgr, openParams)`**.
   - If `*(uint32_t*)(questMgr + 0x64C) != 0`, call `g_fnClearQuest(questMgr)` (and if still non-zero, zero `questMgr + 0x64C`).
   - Call **`g_fnAcceptQuest(questMgr, questId)`**; verify `*(uint32_t*)(questMgr + 0x64C) == questId`. Record `g_pinAcceptedQuest = questId`.
   - Set `g_pinPhase = PinPhase::WaitHudOpen`, `g_pinWaitTicks = 0`, `g_pinWaitDeadlineMs = now + 2500`.

2. **Stage B — Trigger Real UI Flow `0x08362AC1` (Tick 1..N in `HookedRunCallbacks`)**:
   - Require `g_pinWaitTicks >= 2` (let `ControllerHudQuestReady::Update` run at least one frame after `AcceptQuest` + `SetMatchingParams`) AND `void* hudCtrl = FindHudQuestReadyController()`.
   - Read `int32_t hudState = *(int32_t*)((uint8_t*)hudCtrl + 0x188)`.
   - Once `hudState == 1 || hudState == 2`:
     - Reset counters (`g_pinSearchHits = 0`, `g_pinGetResHits = 0`, `g_pinJoinHits = 0`, `g_pinJoinedLobby = false`, `g_pinHttpSignaled = false`, `g_pinFinalRes = -1`, `g_pinLastErr = 0`).
     - Arm **`g_pinActive = true`**, `g_pinArmedAtMs = now`, `g_pinPhase = PinPhase::Matching`.
     - Invoke **`g_fnHudQuestReadyConfirm(&hudCtrl)`**!
     - Immediately verify:
       - If `*(uint32_t*)(questMgr + 0xA38) != 0`: player does not meet quest start requirements! Disarm `g_pinActive = false`, set `g_pinError = "quest_requirements_not_met"`, restore `g_savedMatchParams`, signal `g_pinDoneEvent`.
       - Else if `!g_fnIsQuestReadyFlowOpen()`: blocked by UI guard! Disarm `g_pinActive = false`, set `g_pinError = "hud_confirm_blocked"`, restore `g_savedMatchParams`, signal `g_pinDoneEvent`.
   - If deadline expires before `hudState` becomes `1` or `2`: fail cleanly (`"hud_not_ready"`), restore `g_savedMatchParams`, clear quest, signal `g_pinDoneEvent`.

3. **Stage C — During `QuickMatchStateHost` (`HookedQuickMatchTick`, `HookedSearchLobby`, `HookedIsSearchFinished`, `HookedGetSearchResults`, `HookedJoinLobbyMethod`)**:
   - **While `g_pinActive == true`**:
     - `HookedSearchLobby` / `HookedIsSearchFinished` / `HookedGetSearchResults`: on 1st search (`g_pinSearchHits == 1`), return `&g_fakeSearchVec`; on any subsequent search (`> 1`), return `&g_emptySearchVec` so `MatchingImpl` can never fall back to random PlayFab lobbies.
     - `HookedJoinLobbyMethod`: when `joinReq[0x61] != 0`, increment `g_pinJoinHits` and enforce `*(uint32_t*)(joinReq + 0x64) = g_pinQuestId`.
     - `HookedQuickMatchTick`:
       - **Config Key 17 Hold**: On `state == 1 && substate == 2`, zero `*(uint64_t*)(gameMgr + 0x6C810) = 0` (bypass 11 s cooldown), cap `matchingImpl + 0xB0` to `1`, and if config key `17` node (`netCtx + 0x270`) has `val > 0`, save `(g_savedKey17Node, g_savedKey17Val, g_hasSavedKey17 = true)` and write `0`. **Do NOT restore it after `g_origQuickMatchTick` returns!** Keep it `0` until `QuickMatchStateHost` exits (`postState == -1` or safety disarm) so `LobbyPlayFab` ctor (`sub_14294CAD0`), `OnJoinLobbyCompleted` (`sub_143BD10F0`), and `OnLobbyUpdated` (`sub_143BD3780`) all run in `LobbyPlayFabMatching` mode.
       - On `state == 1 && substate == 4`: if `g_pinSearchHits > 0`, cap `matchingImpl + 0xB0` to `0`.
       - On `state == 3 && substate == 2`: **ALWAYS active while `g_pinActive` is true (even if `g_pinJoinedLobby` was already set!)** — if `err = *(int32_t*)(fsm + 0x34)` is neither `0` nor `14`, save `g_pinLastErr = err` and rewrite `*(int32_t*)(fsm + 0x34) = 15` (Cancelled). This guarantees `QuickMatchStateHost` routes to State 10 (if not in lobby) or State 5 LeaveLobby → State 10 (if in lobby), **never** State 4 (`CreateLobby` + Town reload).
       - **Early HTTP 200 notification (without disarming `g_pinActive`!)**: When `!g_pinHttpSignaled && g_pinJoinHits > 0 && IsInPlayFabLobby()`:
         - Set `g_pinJoinedLobby = true`, `g_pinHttpSignaled = true`, `g_pinFinalRes = 0`, and `SetEvent(g_pinDoneEvent)`.
         - **Keep `g_pinActive = true`!** (So 2/4 rooms that stay in `MatchingImpl` State 5 for 30–60 s waiting for more players return HTTP 200 immediately without hitting Go's 25 s timeout, while remaining protected against random-lobby fallback and State 4 until matching completes.)
       - **True Pin Disarm (`postState == -1`)**:
         - Restore saved config key `17` value (`if (g_hasSavedKey17 && IsReadableRange(g_savedKey17Node, 0x20)) *val = g_savedKey17Val; g_hasSavedKey17 = false;`).
         - Set `g_pinActive = false`, `g_pinPhase = PinPhase::Idle`.
         - Read `finalRes = *(int32_t*)(fsm + 0x08)` (`0` = matched; `1` = error; `2` = cancelled).
         - If `finalRes == 0`:
           - Clear `g_pinAcceptedQuest = 0`, `g_hasSavedMatchParams = false`.
           - **Do nothing else!** UI flow `0x08362AC1` now owns the room and automatically executes `CheckMatchingResult` → `ChangePartyJoinEnable` (bit 29) → `DecisionStartQuestOnMulti` (`MultiQuestPartyEntityContainer::syncStart`, P2P `0xC`/`0xD`, bit 5 × 2) → `QuestReadyStartQuest` (`QuestFade` → `scene 3 -> 4 -> 5 -> 6`)!
         - If `finalRes != 0`:
           - If `!IsInPlayFabLobby()`: restore `g_savedMatchParams` via `g_fnSetMatchingParams` and clear `g_pinAcceptedQuest` via `ClearPinnedQuestIfNeeded()`.
         - If `!g_pinHttpSignaled`: set `g_pinFinalRes = finalRes`, `g_pinHttpSignaled = true`, `SetEvent(g_pinDoneEvent)`.

4. **Safety TTL (`HookedRunCallbacks`)**:
   - Use a **180-second** TTL for `g_pinActive` (since 2/4 rooms legitimately wait up to ~60–120 s in `MatchingImpl` State 5 while the game's native "Matching..." UI is on screen), OR disarm immediately if `g_pinArmedAtMs` is >3 s old AND `!IsQuickMatchFsmActive()` AND `!g_fnIsQuestReadyFlowOpen()`. Always restore `g_savedKey17Node` on safety disarm.

---

## 8. Diagnostic Fields Recommended for `/health`

To make live verification by `@verifier` instant and unambiguous, expose these fields in `qm_pin` (keep `/health?lite=1` fast):
- `has_real_qm_entry`: bool (all 4 new AOBs resolved)
- `ui_flow_open`: bool (`g_fnIsQuestReadyFlowOpen()`)
- `hud_state`: int (`*(int32_t*)(hudCtrl + 0x188)`, or `-1` if not found)
- `match_type_1beb8`: int (`*(uint32_t*)(gameMgr + 0x1BEB8)`)
- `qm_result_6c80c`: int (`*(uint32_t*)(gameMgr + 0x6C80C)`)
- `req_check_a38`: int (`*(uint32_t*)(questMgr + 0xA38)`)
- `pin_phase`: string (`"idle"`, `"wait_hud"`, `"matching"`)
- `key17_held`: bool (`g_hasSavedKey17`)
