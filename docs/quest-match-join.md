# 任务匹配房间「一键加入」实现、根因分析与验证指南

> 版本基线：游戏 `granblue_fantasy_relink.exe`（2026-12-03 patch）、插件 build `2026-12-09.3`、
> 客户端 `gbfr-lobby-browser.exe`（2026-12-09 构建）
> IDB：`E:\SteamLibrary\steamapps\common\Granblue Fantasy Relink\granblue_fantasy_relink.exe.i64`
> 详细逆向与 C++ 规格：`docs/quest-match-real-path.md`
> 历史阶段记录：`docs/quest-match-join-hang.md`（第一阶段：卡加载）、`docs/room-depart-hang.md`（第二阶段：卡准备出发）

---

## 0. 一句话结论

早期方案（build `.14`–`.31`）在 PlayFab Lobby / Party 层面其实已经加入成功，但因为**直接调用 `EnterQuickMatchFSM`（`sub_1403DB1A0`）绕过了父级 UI 行为树流程 `0x08362AC1`**，加上错误轮询写 `ReadyMgr` 位（把 **bit 13 = 取消匹配** 误当作就绪位）和过早释放 `g_pinActive` / 配置键 17，导致无法进入准备、手动准备被房主拒绝退回未准备、队友卡在 `ChangePartyJoinEnable`（bit 29 屏障）且永不触发场景出发（`scene 3 → 4 → 5 → 6`）。

**现已定位全部 5 项根因并完成端到端修复与实机验证（build `2026-12-09.1` 验证 4 人任务匹配进本成功，build `2026-12-09.2` 完成零开销热路径优化与 4 人延迟面板全员补齐，build `2026-12-09.3` 新增 `Switch 2`（平台 5）全链路支持与确定性玩家游戏内昵称解析）**：
1. 改为走游戏原生任务准备 HUD 入口：**`GameMgr::SetMatchingParams(matchingType=0 公开匹配)` → `ClearQuest / AcceptQuest` → 等 2 帧 HUD 就绪 → 调用 `ControllerHudQuestReady::OnConfirmPressed`（`0x14265DD10`）打开真实 UI 流程 `0x08362AC1`**；
2. 彻底移除有害的 `ApplyAutoReadyForLocalSlot()`（不再手动写 bit 13 / bit 29），由 `0x08362AC1` 原生驱动 `StartMatchingHost` → `CheckMatchingResult` → `ChangePartyJoinEnable`（bit 29）→ `DecisionStartQuestOnMulti`（`MultiQuestPartyEntityContainer::syncStart`，P2P `0xC`/`0xD` + bit 5 × 2）→ `QuestReadyStartQuest`（`scene 3 → 4 → 5 → 6`）；
3. 将 HTTP 200 提前返回（`g_pinHttpSignaled`）与 `g_pinActive` / 配置键 17 置零生命周期解耦，保持 pin 与 key 17 = 0 直到 `QuickMatchStateHost` 退出（`postState == -1`）；
4. **零每帧掉帧优化（build `2026-12-09.2`+）**：所有诊断探针默认关闭（仅在请求非 lite `/health` 或 `/health?probe=1` 时按需开启 15s，`?probe=0` 立即关闭）；`IsInExeImage` 缓存可读 PE 节区间跳过 `VirtualQuery`；Go 客户端 `CheckHealth` 改为请求 `/health?lite=1`；正常游戏与匹配热路径每帧 **0 次 `VirtualQuery`、0 次 `EnterCriticalSection`**；
5. **游戏内玩家昵称、`Switch 2`（平台 5）与 4 人延迟面板（build `2026-12-09.3`）**：插件与 Go 客户端均通过 8 组 IDA 验证的唯一 AOB（无堆扫描）确定性读取 `LobbyPlayFab` 成员表、`LocalProfile`、`SaveRoot`（含 AI 队友过滤）与 `SBA_SLOT_HANDLES`，输出 `in_game_name`、`platform_name`、`slot`、`leader` 与平台枚举（`0=Windows / 1=Steam / 2=PS4 / 3=PS5 / 5=Switch 2`）；Go 端在主界面新增 `Switch 2` 筛选与徽章、在延迟悬浮窗以游戏内昵称为主显示（含 `[房主]` / `[平台]` / `(本机)`、远端按槽位优先、本机置底），并通过 10 分钟 EntityID 缓存与本地 `ReadProcessMemory` 兜底实现跨场景保留昵称及免重启兼容旧版 DLL。

详细 IDA 证据、轨迹回放与全部 AOB/偏移见 [`docs/quest-match-real-path.md`](quest-match-real-path.md)。

---

## 1. 当前产品行为

| 房间类型 | 列表展示 | 一键加入 | 说明 |
| --- | --- | --- | --- |
| 自由大厅 | ✅ | ✅ 进程内直连（`+connect_lobby` 回调） | 正常可用（3s 超时，未加载插件时回退复制会话 ID） |
| 任务匹配 | ✅（任务名/#HEX/难度/战力/人数/平台/房主/会话ID） | ✅ 原生 UI 流程 `0x08362AC1` + 匹配 pin | 恢复「全部房间 / 任务匹配 / 自由大厅」切换、点击「加入」/「直接加入房间」与双击进房（25s 超时 + 完整中文错误提示） |

延迟悬浮窗（`延迟显示`）与平台支持：
- 主界面房间列表新增 **`Switch 2`（平台枚举 `5`）**与 **`Windows`（`0`）**识别（缺失 `leader_platform` 正确默认 `-1`「未知」），筛选栏新增 `Switch 2` 复选框与独立配色徽章；
- `GET /party` 除 `local`、`platform` 外，新增 **`in_game_name`（游戏内角色/玩家名）**、**`platform_name`**、**`slot`（`0..3`，缺失为 `-1`）**与 **`leader`（房主标记）**；
- 列表顺序为**远端队友置顶（按 `Slot 0..3` 升序 → 已连接 `UniqueID` 升序 → 连接中成员）、`(本机)` 置底**，确保 4 人满房时 3 名队友永不被挤出视口；
- 摘要栏精简为单行 `区域 / 中继 / 人数`，紧凑行距在 `544×285`、`font_size: 17` 下可无裁切完整显示 4 行，并在更大字号（如 20）时自动通过 `SetSize` 增高默认最小高度（不缩小用户拉高后的窗口）；
- 玩家列优先显示 `游戏内昵称` + `[房主]`（若为房主）+ `[平台]`（`Steam / PS4 / PS5 / Switch 2 / Windows`）+ `(本机)`（仅在无昵称回退为 EntityID 时附 `#UniqueID`），无其他成员时显示 `等待其他联机成员接入…`。

---

## 2. 整体链路

```
PlayFab（生产 TitleID 由启动时动态获取）
   │  FindLobbies（拉取大厅列表与 search_data）
   ▼
Go 客户端 gbfr-lobby-browser.exe
   │  解析 Lobby 列表（lobby_id / connection_string / quest_id / search_data …）
   ├─ HTTP 127.0.0.1:28810  ─────────────► 插件（游戏进程内）
   │     GET  /health?lite=1 轻量状态（Go 默认轮询，不触发诊断探针，512 KB 兼容旧版 DLL）
   │     GET  /health        完整诊断与探针数据（自动开启 15s 探针窗口，供 watch_room.ps1 使用；支持 ?probe=1/0）
   │     GET  /party         Party 网络快照（按需采样 3.5s 窗口，合并 id_container 与跨房昵称缓存）
   │     POST /join          进程内加入（自由大厅 / 任务匹配原生 UI 流程）
   │     GET  /ready         诊断用按需位切换（不再自动触发）
   ▼
插件 plugin/gbfr_join_bridge.cpp（以 xinput9_1_0.dll 代理方式加载，build 2026-12-09.3）
   │  IAT hooks：SteamAPI_RunCallbacks、PartyStartProcessingStateChanges、PartyCleanup、
   │             PFLobbyGetLobbyProperty / SearchProperty / MemberProperty（PFEntityKey.id → 昵称/平台）、
   │             PFMultiplayerStartProcessingLobbyStateChanges
   │  vtable hooks：LobbyPlayFab::JoinLobby(slot10)、QuickMatchStateHost tick(slot6)、
   │               LobbyPlayFabSearch(SearchLobby/IsSearchFinished/GetSearchResults)
   ▼
游戏原生链路：
   GameMgr::SetMatchingParams(Open) → AcceptQuest → ControllerHudQuestReady::OnConfirmPressed
   → UI Flow 0x08362AC1：
      StartMatchingHost (QuickMatchStateHost + MatchingImpl)
      → CheckMatchingResult (gameMgr+0x6C80C == 1)
      → ChangePartyJoinEnable (ReadyMgr bit 29 全员屏障)
      → DecisionStartQuestOnMulti (MultiQuestPartyEntityContainer::syncStart, P2P 0xC/0xD + bit 5 × 2)
      → QuestReadyStartQuest (QuestFade, scene 3 → 4 → 5 → 6)
```

插件通过 **28 组唯一 AOB 扫描 + RIP 相对地址解析**定位全部目标（20 组进房/探针 AOB + 8 组玩家游戏内昵称 AOB，全部在 IDA `.text` 唯一 1 匹配，适配 ASLR，无硬编码绝对地址）。

---

## 3. 真实任务匹配加入流程（build `2026-12-09.1`）

`POST /join`（`is_quest_match: true`）在 HTTP 线程校验 `lobby_id`、`connection_string` 与多联任务 `quest_id`（`(questId & 0xF00000) == 0x400000`），随后交由主线程 `HookedRunCallbacks` 按三阶段执行：

### Stage A — 准备任务与公开匹配参数（Tick 0）
1. **前置检查 `CheckQuestMatchPreconditions`**：
   - 必须全部钩子与 4 组真实 UI 入口 AOB 均就绪（`has_real_qm_entry == true`）；
   - 位于城镇（`scene == 3`）、当前未在 PlayFab Lobby、`joinLobby` 空闲、无活跃 QM FSM（`*fsmSlot == 0`、`gameMgr+0x6C80C != 1`、`+0x6C824 == 0`、`+0x6C848 == 0`）、无模态弹窗；
   - UI 流程 `0x08362AC1` 未打开（`!SafeIsQuestReadyFlowOpen()`）；
   - 视图 `0xF2E1E364` 中存在 `ControllerHudQuestReady`（组件类型哈希 `0x0714F5A1`）；
   - 快速镜像检查 `OnConfirmPressed` 内部守卫：无遮挡层（`0x76634DBA`）、无过场锁（`*(*g_ppCutsceneBlock) <= 1`）、无输入锁（`(*(*g_ppInputLock + 0x1A) & 1) == 0`）。
2. 备份 `gameMgr + 0x1BEB8` 的 24 字节匹配设置，将 `matchingType` 设为 `0`（Open Matchmaking，默认启动值 `1` 会导致 `IsRandomMatching` 返回 false 而单人离线出发），调用 **`GameMgr::SetMatchingParams`（`0x14039F1A0`）**。
3. 若 `QuestManager+0x64C` 有残留任务则先 `ClearQuest`（必要时清零 `+0x64C`），再调 `AcceptQuest(questMgr, targetQuestId)` 并校验 `+0x64C == targetQuestId`。
4. 填充 `FakeLobbyInfo`（`0x158` 字节，`lobbyId` 在 `+0x78`、`connectionString` 在 `+0xC8`，与 `sub_142953C90` / `sub_14039F780` 布局严格一致）。
5. 进入 `PinPhase::WaitHudOpen`（2.5 秒超时），通知 HTTP 线程前置进入成功。

### Stage B — 触发真实 UI 流程 `0x08362AC1`（Tick 2+）
1. 至少等待 2 帧，让 `ControllerHudQuestReady::Update`（`0x14265B560`）把 `*(int32_t*)(hudCtrl + 0x188)` 推进到 `1`（opening）或 `2`（open）。
2. 清零 `gameMgr+0x6C810`（跳过 11s 匹配冷却）、清零成员属性探针、调用 **`HoldConfigKey17Zero()`** 将配置键 17（`netCtx+0x270`）保持为 `0`、置 `g_pinActive = true`、`g_pinPhase = PinPhase::Matching`。
3. 调用 **`ControllerHudQuestReady::OnConfirmPressed(&hudCtrl)`（`0x14265DD10`）**：
   - 原生执行任务条件检查并写入 `questMgr+0xA38`；
   - 原生写入 `questMgr+0x76C`（`IsSelectedQuestMulti` 必需）；
   - 原生调用 `UiFlowMgr::OpenFlow(0x08362AC1)` 打开任务准备 UI 流程。
4. 立即检查结果：
   - 若 `*(uint32_t*)(questMgr + 0xA38) != 0` → 玩家不满足任务开启条件：恢复 key 17 与匹配设置，返回 `409 quest_requirements_not_met`；
   - 若 `!SafeIsQuestReadyFlowOpen()` → 被游戏内 UI 守卫拦截：清理并返回 `409 hud_confirm_blocked`。

### Stage C — `QuickMatchStateHost` 期间的 Pin 与解耦生命周期
1. **搜索重定向**：`g_pinActive == true` 时，`HookedSearchLobby` 返回 `0`，`HookedIsSearchFinished` 返回 `true`，`HookedGetSearchResults` 首次返回 `&g_fakeSearchVec`，第 2 次及以后返回 `&g_emptySearchVec`（防止失败后回退到随机野房）。
2. **State 1 / State 3 保护**：
   - `state == 0` / `state == 1 && substate == 2`：维持 `HoldConfigKey17Zero()`（绝不在 tick 返回后提前恢复，确保 `LobbyPlayFab` 构造、`sub_143BD10F0`、`sub_143BD3780` 全程处于 `LobbyPlayFabMatching` 模式）、压制 `matchingImpl+0xB0` 重试计数、清 `gameMgr+0x6C810`；
   - `state == 3 && substate == 2`：在 `g_pinActive` 期间持续生效（即使已加入 Lobby）；若 `fsm+0x34` 非 `0`/`14`，记录 `g_pinLastErr` 并改写为 `15`（Cancelled），保证绝不落入 State 4（`CreateLobby` + 城镇重载）。
3. **HTTP 提前完成（不解除 pin）**：当 `g_pinJoinHits > 0 && IsInPlayFabLobby()` 时，置 `g_pinJoinedLobby = true`、`g_pinHttpSignaled = true`、`g_pinFinalRes = 0` 并触发 `g_pinDoneEvent` 让 `/join` 立即返回 200（避免 2/4 房间等队友时触发 Go 的 25s HTTP 超时），同时**保持 `g_pinActive = true` 和 key 17 = 0**。
4. **真正解除 pin（`postState == -1`）**：
   - 恢复配置键 17，置 `g_pinActive = false`、`g_pinPhase = Idle`；
   - 若 `finalRes == 0`：清空 `g_pinAcceptedQuest` 与 `g_hasSavedMatchParams`，**不再干预任何游戏状态**——UI 流程 `0x08362AC1` 自动推进 `CheckMatchingResult` → `ChangePartyJoinEnable` → `DecisionStartQuestOnMulti` → `QuestReadyStartQuest` 出发进本；
   - 若 `finalRes != 0` 且 `!IsInPlayFabLobby()`：通过 `CleanupAbortedQuestMatch()` 恢复旧的 24B 匹配参数并清理任务。
5. **安全兜底 TTL**：180 秒超时，或在 armed > 3s 且 `!IsQuickMatchFsmActive() && !SafeIsQuestReadyFlowOpen()` 时自动解除 pin 并恢复 key 17。

---

## 4. 关键逆向锚点与更正说明

完整 AOB 字节序列、RIP 偏移与反编译证据见 [`docs/quest-match-real-path.md`](quest-match-real-path.md) §5–§6。

### 4.1 本次新增的 4 组核心入口锚点（IDA 全 `.text` 唯一 1 匹配）

| 符号 | IDA VA (`0x140000000`) | RVA | 作用 |
| --- | ---: | ---: | --- |
| `ControllerHudQuestReady::OnConfirmPressed` | `0x14265DD10` | `0x265DD10` | 原生 HUD 确认回调 `void __fastcall(void** ppHudCtrl)`，校验条件并打开 `0x08362AC1`；同时提取 `IsBlockingOverlayOpen` (`0x140C29B30`)、`qword_147CEB788`、`qword_14712BEC8` |
| `UiFsmMgr::FindViewByHash` & `g_ppUiFsmMgr` | `0x140AA2D40` / `0x147D29108` | `0xAA2D40` | 由 `QuestReadyHudOK` (`0x141CDF3C0`) 提取；按视图哈希 `0xF2E1E364` 查找 `HudQuestReady` 视图（输出为 8B 原始 `void*`） |
| `IsQuestReadyFlowOpen` & `g_ppUiFlowMgr` | `0x143289F00` / `0x147D28E10` | `0x3289F00` | 检查 `0x08362AC1` 是否处于活跃或待打开队列（注意函数内部未判空 `*g_ppUiFlowMgr`，调用前必须经 `SafeIsQuestReadyFlowOpen` 校验可读） |
| `GameMgr::SetMatchingParams` | `0x14039F1A0` | `0x39F1A0` | 写入 `gameMgr+0x1BEB8` 的 24B 匹配参数并同步存档/通知观察者（`matchingType=0` 为公开匹配） |

### 4.2 `ReadyMgr`（`qword_147131DE8`）位语义更正

此前文档误将 bit 13 当作“就绪”并每 400ms 写入，现经 `word_1459B45EC` 及全部 47 处调用点核实，真实含义为：

| Bit | 8 字节槽位偏移 / 掩码 | 真实含义 | 核实调用点 |
| ---: | --- | --- | --- |
| **0** | byte `+0`, `0x01` | **任务就绪（Ready / Standby）** | `QuestReadyIsReady` (`0x141D64090`)、`QuestReadyCancelReady`、`QuickMatchStateHost` State 1、房主拒绝 `0x140BC41C0` → 客端清除 `0x140BC4390` |
| **5** | byte `+0`, `0x20` | **`MultiQuestPartyEntityContainer::SyncState` 双重同步屏障** | `sub_140B32E20` / `sub_140B35D00` / `sub_140B35D30` / `sub_140B364D0` |
| **12** | byte `+1`, `0x10` | `QuickMatchStateHost` State 8 客端重试屏障 | `sub_142A39330` / `sub_142A3C760` |
| **13** | byte `+1`, `0x20` | **`QuickMatch` 取消/中止匹配旗标（不是 Ready！）** | `sub_143AD03A0`（置位）、`sub_143ACFD30` / `sub_143AD0010`（轮询中止） |
| **14** | byte `+1`, `0x40` | `QuickMatchStateHost` State 1 已在大厅屏障 | `sub_142A39330` |
| **29** | byte `+3`, `0x20` | **`ChangePartyJoinEnable` 锁房后全员屏障** | `sub_141CE2090`（房主）、`sub_141CE2820`（客端）、`sub_141CE1D10`（退出清零） |
| **30** | byte `+3`, `0x40` | `ChangePartyJoinEnable` 中止屏障 | `sub_141CE2090` / `sub_141CE2820` / `sub_141CE1D10` |

### 4.3 成员属性与延迟悬浮窗映射（`0x143BD3A01`）

经 `sub_143BD2B90`（`MemberAdded`）、`sub_143BD3780`（`LobbyUpdated`）全部 6 处调用点与 `sub_14255EC70`（`PartyEndpointCreated`）验证：
- `PFLobbyGetMemberProperty(PFLobbyHandle lobby, const PFEntityKey* member, const char* key, const char** value)` 的第 2 个参数是 `const PFEntityKey*`（`{ const char* id; const char* type; }`，16 字节）；
- `member->id` 与 `PartyEndpointGetEntityId` 返回的 ASCII PlayFab Entity ID 字符串完全一致；
- 插件在 `HookedGetMemberProperty` 中受 `g_peerMetaLock` 保护记录 `entity_id → {name, platform}`（包含主动 `PFLobbyGetMemberPropertyKeys` 首次枚举），在 `CollectPartySnapshotJson`（`GET /party`）中关联输出 `name` 与 `platform`，并在 `HookedPartyCleanup` 或 lobby 句柄切换时自动清理过期缓存。

---

## 5. PlayFab 数据面（search data 关键字段）

| key | 样例 | 实际含义 |
| --- | --- | --- |
| `number_key7` | `211` | `network_version` |
| `number_key9` | `1` / `0` | `1` = 任务匹配房，`0` = 自由大厅 |
| `number_key10` | `1..9` | **匹配状态枚举（非人数！）**：`1`=加入中、`2`=房主招募中、`3`=4/4 满员匹配完成、`4`=客端完成、`5`=房主更新完成、`6`=已取消（`err=15`）、`7`=招募超时不满 4 人出发（`err=13/14`）、`8/9`=错误（`err=12`） |
| `number_key12` | `4240129` | `quest_id` |
| `number_key13` | `100` / `110` | 难度/阶级 |
| `number_key15` | `37000` / `45000` | 战力或等级门槛 |
| `number_key19` | `0` / `3` | 区域（与 `region` 属性一致） |
| `number_key22` | `0` / `1` | `fill_support_character`（支援角色自动加入：`1` = 开启，`0` = 关闭；自由大厅亦会写入房主保存的该项偏好，并非“是否已开打”） |

`member_platform` 实测值：`Steam`、`PlayStation4`、`PlayStation5`、`Switch2`（Go 延迟悬浮窗已将 `PlayStation4`/`PlayStation5` 规范化显示为 `PS4`/`PS5`）。

---

## 6. 遇到的阻碍与根因解决总表

| # | 现象 | 根因 | 状态 |
| --- | --- | --- | --- |
| 1 | 加入后停在加载界面 | `LobbyPlayFab` 校验请求中的 `isQuestMatch/questId`，不一致写 `err=34` 且不派发失败事件 | ✅ 已解：pin 时补 `req+0x61=1`、`req+0x64=questID` |
| 2 | 补丁从不命中 | 旧代码拿 `ConnectionString` 比对 `req+0x20`（实为 LobbyId） | ✅ 已解 |
| 3 | 进第二个房时任务上下文错位 | `QuestManager+0x64C` 残留上个房间任务 | ✅ 已解：Clear → Accept → 校验 → 必要时强清 |
| 4 | 插件偶发闪退 | ① `PFLobbyGetMemberProperty` 漏传第 4 参数；② 在未验证句柄上调 PlayFab API | ✅ 已解：4 参数转发；移除未验证句柄调用，全量 `IsReadableRange`/`SafeReadCString` 守卫 |
| 5 | 进入准备后又变回未准备 | ① `ApplyAutoReadyForLocalSlot` 误写 bit 13（中止匹配）和越界写 bit 29；② 脱离 `0x08362AC1` 手动点准备被房主 `0x140BC41C0` 拒收并由客端 `0x140BC4390` 清零 bit 0 | ✅ 已解（`2026-12-09.1`）：删除 `ApplyAutoReadyForLocalSlot()`，走真实 `OnConfirmPressed` → `0x08362AC1` 流程 |
| 6 | 房满后卡「准备出发」永不进本 | 直接调 `sub_1403DB1A0` 绕过 UI 流程 `0x08362AC1`，客户端从未执行 `ChangePartyJoinEnable`（bit 29）、`DecisionStartQuestOnMulti`（`MultiQuestPartyEntityContainer::syncStart`）与 `QuestReadyStartQuest`；同时缺少 `SetMatchingParams(0)` 且过早 disarm pin / key 17 | ✅ 已解（`2026-12-09.1`）：详见 `docs/quest-match-real-path.md` |
| 7 | Go 客户端误报「未加载进程内插件」 | `CheckHealth` 读取上限仅 16 KB（完整 `/health` 实测可达 ~90 KB）且 `HealthStatus.QMPin` 仅接受 `bool` 而不接受 `{active: ...}` 对象 | ✅ 已解：上限提至 512 KB + 自定义 `HealthStatus.UnmarshalJSON` + Go 默认轮询 `/health?lite=1` |
| 8 | 延迟悬浮窗缺 1 名队友 / 出现 `-1 ms` 或昵称丢失 | ① `(本机)` 放首行 + 摘要栏换行把 4 人房第 4 行挤出 `544×285` 视口；② `PartyCleanup` 清空昵称缓存、15 位去前导 0 EntityID 失配、多 Party 网络首项截断、未合并 `id_container` 连接中槽位 | ✅ 已解（`2026-12-09.2`）：远端优先/本机置底 + 单行摘要 + 自动最小高度 + 跨房昵称缓存 + 归一化匹配 + `id_container` 合并 |
| 9 | 任务匹配阶段起帧率下降 | 热路径钩子（`PartyStartProcessingStateChanges`、`StartProcessingLobbyStateChanges`、`GetSearchProperty`、`GetLobbyProperty`、`RunCallbacks`、`QuickMatchTick`）每帧高频调用 `VirtualQuery` 与 `EnterCriticalSection` | ✅ 已解（`2026-12-09.2`）：按需探针开关（`IsProbeActive`）+ `IsInExeImage` 快速路径 + 锁无关原子时间戳 + 100ms 轮询节流，正常游戏热路径每帧 0 `VirtualQuery` / 0 锁 |

---

## 7. 插件诊断字段与 HTTP 接口

### `GET /health` 与 `GET /health?lite=1` / `?probe=1` / `?probe=0`
- `GET /health?lite=1`（Go 客户端默认调用）仅返回顶层状态、`quest_join`、`last_join_request` 与 `qm_pin`，**不会激活高频诊断探针**；
- `GET /health`（供 `tools/watch_room.ps1` 录制完整 `lp_trace` / `lobby_probe` / `room_trace`）或 `?probe=1` 会激活 15 秒探针采样窗口；`?probe=0` 可立即关闭探针；
- `qm_pin` 包含 8 个关键诊断字段（`ui_flow_open` / `hud_state` 仅在探针开启时由主线程按 250ms 节流采样，HTTP 线程不调用任何游戏虚函数）：
  - `has_real_qm_entry`：4 组真实 UI 入口 AOB 是否全部解析成功
  - `ui_flow_open`：UI 流程 `0x08362AC1` 是否处于开启/排队状态
  - `hud_state`：`ControllerHudQuestReady+0x188`（`0`=关、`1`=展开中、`2`=已展开、`3`=关闭中、`-1`=未找到）
  - `match_type_1beb8`：`gameMgr+0x1BEB8`（`0`=Open Matchmaking，`1`=Closed/Solo）
  - `qm_result_6c80c`：`gameMgr+0x6C80C`（`0`=无、`1`=匹配成功、`2`=取消、`3`=错误）
  - `req_check_a38`：`questMgr+0xA38`（`0`=满足开启条件、`1`=不满足条件）
  - `pin_phase`：`"idle"` / `"wait_hud"` / `"matching"`
  - `key17_held`：配置键 17 是否正被置零保持

### `GET /party`（build `2026-12-09.3`）
- 每次调用激活 3.5 秒按需 Party 采样窗口（1 Hz，空闲关闭悬浮窗后自动停止采样）；所有内核安全读取（`SafeCopyMem` / `ReadProcessMemory(GetCurrentProcess(), ...)`）仅在 1 Hz 采样内执行，零每帧热路径开销；
- 存在多个 Party 网络时自动选择端点数最多的网络（平局优先包含本机端点的网络）；
- 通过一次性解析的 8 组唯一 AOB（`LobbyPlayFab` 成员表 `0x180/0x188/stride=0x60/slot=+0x28`、`LocalProfile +0x434`、`SaveRoot` `online=0xDC0 / active=0xD40` + `CharaData` `name=+0x34F8 / slot=+0x3524 / id=+0x3528` 含 AI 过滤、`SBA_SLOT_HANDLES`）与 `leader_name` / `id_container` 融合，返回 `local`、`leader`、`slot`、`entity_id`、`name`、`in_game_name`、`platform_name`、`platform`、`unique_id`、`rtt_ms`、`connection_state`、`is_relay`、`connection_type`，并持久回写至跨房间 `g_peerMetaByEntityId` 缓存；
- Go 客户端在 `internal/gamejoin/names_windows.go` 中内置同样的确定性 AOB 直读兜底与 10 分钟 EntityID 身份缓存（`PartyPeer.UnmarshalJSON` 对旧版 DLL 省略的 `slot` 默认解码为 `-1`），保证任务 ↔ 城镇切换期间昵称不丢失，且兼容未重启游戏的旧版插件。

### `POST /join` 新增错误码（任务匹配）
`invalid_quest_id` (400)、`hud_unavailable` (409)、`hud_not_ready` (409)、`hud_wait_aborted` (409)、`hud_confirm_blocked` (409)、`quest_requirements_not_met` (409)、`accept_quest_failed` (500)，Go 客户端均已映射为中文提示。

---

## 8. 构建、安装与实机验证步骤

```powershell
# 1) 构建插件（产出 plugin\xinput9_1_0.dll 与 plugin\gbfr_join_bridge.dll）
cmd /c "cd /d plugin && build_plugin.bat"

# 2) 验证并构建 Go 客户端
go vet ./...
go test -race -count=1 ./...
go build -o gbfr-lobby-browser.exe .

# 3) 关闭正在运行的游戏后，安装新版代理 DLL 到游戏目录
powershell -NoProfile -ExecutionPolicy Bypass -File tools\install_plugin.ps1

# 4) 重新启动游戏并进入城镇，验证插件健康状态与真实 UI 入口钩子
Invoke-RestMethod http://127.0.0.1:28810/health?lite=1 | ConvertTo-Json -Depth 4
# 期望确认：
#   build              == "2026-12-09.3"
#   has_hook           == true
#   has_quest_hook     == true
#   has_qm_hooks       == true
#   qm_pin.has_real_qm_entry == true
#   qm_pin.scene       == 3

# 5) 启动 gbfr-lobby-browser.exe 验证：
#   - 顶部桥接徽章显示「进程内直连已就绪」（通过 GET /health?lite=1 获取，不触发重探针）
#   - 筛选栏确认新增「Switch 2」复选框，Switch 2（platform=5）房主显示独立徽章
#   - 打开设置 → 开启「延迟显示」悬浮窗，进入 4 人任务房核对：优先显示玩家游戏内昵称（含 [房主] / [平台] / (本机)），3 名队友按槽位置顶 + (本机) 置底共 4 行完整不裁切，任务结束回城不丢昵称，且匹配与进本全程帧率无明显下降
#   - 切到「任务匹配」或「全部房间」，双击或点「加入」一个可加入的任务匹配房：
#       * 观察游戏内自动接取目标任务、打开任务准备 UI 流程并进入匹配（match_type_1beb8=0）
#       * 房满后不出现“准备又变回未准备”，自动通过 bit 29 / bit 5 同步并出发进本（scene 3 → 4 → 5 → 6）
#   - 可选：并行运行观察脚本记录全过程轨迹
powershell -NoProfile -ExecutionPolicy Bypass -File tools\watch_room.ps1 -Watch -SaveDir docs\traces
```

---

## 9. 安全与工程注意事项

- **加载新版 DLL 必须先关闭游戏再重启**：若游戏进程已启动且加载了系统 `C:\WINDOWS\SYSTEM32\XINPUT9_1_0.dll` 或旧版代理 DLL，须退出游戏后执行 `tools\install_plugin.ps1` 并重新启动游戏，切勿强杀游戏进程。
- **严禁硬编码绝对地址**：所有地址必须通过 AOB 唯一匹配 + RIP 解析获取（适配 ASLR）。
- **全量指针与锁安全**：每次解引用均须经 `IsReadableRange` / `SafeReadCString` 守卫；调用 `IsQuestReadyFlowOpen` 前须校验 `*g_ppUiFlowMgr` 非空且可读；`g_lock` / `g_partyLock` / `g_probeLock` / `g_peerMetaLock` 均在 `DllMain` 初始化且严格无嵌套锁，HTTP 线程绝不直接调用游戏虚函数。
- **禁止再自动写入 `ReadyMgr` 位**：`SetReadyFlag` 会触发网络广播与 UI 状态变更，且 bit 13 为取消匹配旗标；正常流程由 UI 流程 `0x08362AC1` 原生管理所有同步位。
- **相关文档**：
  - [`docs/quest-match-real-path.md`](quest-match-real-path.md)（完整逆向证明、5 组 AOB 与 C++ 规格）
  - [`docs/quest-match-join-hang.md`](quest-match-join-hang.md)（历史第一阶段：加载卡死）
  - [`docs/room-depart-hang.md`](room-depart-hang.md)（历史第二阶段：准备出发卡死）
