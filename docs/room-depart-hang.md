# 任务匹配房满员 → 「准备出发」卡死（不进副本）排查

> 完整实现与阻碍汇总（含最终结论、逆向锚点表、探针字段）见 **`docs/quest-match-join.md`**。
> 本文保留第二阶段排查过程与 ReadyMgr 的证伪记录。

> 现象（2026-12-04 用户反馈）：浏览器加入「任务匹配」房间后，等房内人数满，
> UI 变成「准备出发」，然后不再推进；界面上的计时也不再走动。
> 正常流程应当淡出并切换到任务场景（进副本）。
>
> 涉及版本：`granblue_fantasy_relink.exe`（2026-12-03）+ 插件 build `2026-12-04.14`
> IDB：`E:\SteamLibrary\steamapps\common\Granblue Fantasy Relink\granblue_fantasy_relink.exe.i64`

## 1. 现在的状态（与上一份报告的关系）

`docs/quest-match-join-hang.md` 解决的是「加入后停在加载界面、连 Party 都看得见但进不去」。
当前实现已经能做到：

1. 本地伪造一次任务匹配（`EnterQuickMatchFSM` + 假搜索结果 + `AcceptQuest` + 任务 ID 补丁），
   `LobbyPlayFab` 侧 `err=0 / joining=0`，Party 网络连上；
2. 房间正常出现在游戏里，能看到其他玩家；
3. **房满后客户端确实进入了「准备出发」状态** —— 也就是说房间数据、成员同步这条链路是通的。

所以卡点已经不在「加入」，而在**出发（depart）这一步**：客户端收到“可以出发”之后
没有走场景切换。

## 2. 这次的排查手段：只读探针（build 2026-12-04.14）

不再靠猜，插件新增一套**纯只读**遥测（不写任何游戏状态，不改内存，不转发错误的调用）：

| 项 | 实现 | 能回答的问题 |
| --- | --- | --- |
| `PFLobbyGetLobbyProperty` hook | 记录 key / 读到的值 / 调用次数 / 最近时间 | 出发前后游戏在轮询哪些 lobby 属性，`number_key22`（是否开打）、`number_key10`（人数）等到底读到什么 |
| `PFLobbyGetSearchProperty` hook | 同上 | `number_key9`（任务房）/`number_key12`（任务 ID）是否仍然一致 |
| `PFLobbyGetMemberProperty` hook | 同上 | 成员属性（`member_platform_*` 等）是否被读取；玩家“就绪”信息走不走这里 |
| `PFMultiplayerStartProcessingLobbyStateChanges` hook | 只统计状态变更类型直方图 | 卡住时 lobby 状态变更是否还在到达（彻底静默 = 对端不再发） |
| `PartyStartProcessingStateChanges`（已有 hook） | 增加 Party 状态变更类型直方图 | `18 = EndpointMessageReceived`：出发指令这类 P2P 消息有没有收到 |
| 每 200ms 采样 `room_trace` | scene / net_mode / FSM(state,result,err) / LobbyPlayFab(err,joining,quest) / 当前任务 ID / `ReadyMgr` 就绪位 | 状态机最后停在哪一格，是否还在被推进；任务上下文有没有被清掉 |
| `party_msgs` | 最近 8 条 type 18 状态变更的前 64 字节原始数据（hex） | 直接看房间/出发报文长什么样，出发指令到底有没有到、内容是什么 |

全部通过 `GET /health` 的 `lobby_probe` 字段暴露，`tools/watch_room.ps1` 是它的可读前端。

### 2.1 随 build `2026-12-04.14` 一起落地的代码修复（H2 的直接修补）

原实现里“匹配失败/中断收尾”的 `CleanupAbortedQuestMatch()` 有三处调用点，会在
**QuickMatch FSM 结束**、`scene == 3`、`!IsInPlayFabLobby()` 时触发，
动作是 `SetReadyFlag(0/13/31, 0)` + 清 `gameMgr+0x6CD49` + 可能 `ClearQuest`。

加入成功后 FSM 本来就会结束、场景仍是城镇，一旦某帧 `IsInPlayFabLobby()` 返回 false，
这段收尾就会把**任务上下文和就绪位清掉** —— 而那正是出发流程要用的东西。
build .14 起：只要 `g_pinJoinedLobby == true`（本次匹配确实加入成功），
三处收尾一律跳过，只清插件自己的 `g_pinAcceptedQuest` 记账。

## 3. 这次在 IDA 里定位到的锚点

| 地址 | 含义 |
| --- | --- |
| `0x14019D920` / `0x14019DAB0` / `0x14019DC30` / `0x14019DFC0` | 场景切换请求（带 `Scene Fade`），把场景状态全局 `0x1471177D0` 写成 `4`（切换中） |
| `0x1471177D0` | 场景/阶段状态：`3` = 城镇，`4` = 切换中（插件 `scene` 字段就是它） |
| `0x143ACFD30` / `0x143AD0010` | 4 个玩家槽位的就绪/数据判定（读 `qword_147131DE8`，槽位内 `+9/+11`、`+17/+19`、`+25/+27`、`+33/+35`，`0x20` 位 = ready），UI 与出发流程共用 |
| `0x143BD10F0` | lobby 数据落地：`PFLobbyGetLobbyProperty` × 19（`network_descriptor`、`leader_name`、`leader_platform`、`invitation_identifier` …）+ `PFLobbyGetSearchProperty`（`number_key9/12`），并校验不通过就写 `+0x14 = 34` |
| `0x1445CD0A0` / `0x1445CE040` / `0x1445CE660` | 房主侧 `PFLobbyPostUpdate`：把 11 个 `number_key` 一次性推上去；`number_key22` 由第三个参数决定（`a3 != 0 → "1"`），即“已开打”旗标 |
| `0x144A65D10` 等 | PlayFab 导入桩（`PFMultiplayerStartProcessingLobbyStateChanges` 由主循环 `0x140256FB0` 与 `0x140AF0F90` 调用） |

结论性判断：`number_key22` 只有**写入方**（房主侧）明确，客户端侧目前没找到直接读它的代码 ——
成员侧的“出发”更可能是 **Party 端点的 P2P 消息**或 4 槽位就绪判定驱动，
这两条正是探针重点观察的对象。

### 3.1 首次实测（build .14）得到的结论 + 一个自身 bug

第一次实测（3 人房、quest `4240129`）：

- 加入链路正常：`lobby_props` 读到 `leader_name`/`leader_platform`/`network_descriptor`/`invitation_identifier`，
  `search_props` 读到 `number_key9=1`、`number_key12=4240129`、`number_key10=3`、`number_key22=0`；
- `room_trace` 全程 `scene=3`，FSM 走完后再没出现场景切换请求，`quest` 一直是 `4240129`（上下文没被清），
  `ready` 从 `0x1` 变成 `0x20000001`；
- `search_props.number_key9` 被读了 **1451 次**（其余 key 各 2 次）→ 匹配过滤器仍在被逐帧轮询；
- `lobbyStateChange` 共 13 条、`partyStateChange` 766 条，但类型直方图几乎全落在范围外 → 类型解析不可信（已改为原文 dump）。

同时发现插件自身一个**内存破坏 bug**（`.13`/`.14` 都有，`.15` 已修）：

```
PFLobbyGetMemberProperty 的真实签名是 (lobby, member, key, out)   // 4 个参数
                                    0x143BD3A01 处 rcx=lobby, rdx=member, r8=key, r9=out
```

旧 hook 只声明了 3 个参数并只转发 3 个，PlayFab 会通过**残留的 r9** 写回 `const char**`，
即往随机地址写 8 字节（实测一次会话里发生了 48 次）。因此 `.13`/`.14` 的实测数据不可全信，
这两个版本的插件也可能让游戏状态莫名其妙地坏掉。

`.15` 起：成员属性 hook 按 4 参数转发；同时新增 `lobby_members` 快照
（直接调 `PFLobbyGetLobbyId` / `PFLobbyGetMaxMemberCount` / `PFLobbyGetMembershipLock` /
`PFLobbyGetMembers` / `PFLobbyGetMemberConnectionStatus` / `PFLobbyGetOwner`），
这是“房间到底满没满、成员是不是都 connected”的权威答案。

另外 IDA 侧确认：游戏从成员身上只读身份类属性
（`member_platform_account_id`、`member_platform_user_name`），
**没有“就绪/已加载”这类成员属性** —— 出发信号只可能走 lobby 更新或 Party 报文。

### 3.2 第二次实测（build .15）与两处修正

第二次实测（quest `4240147`，房主 `YoMing`，platform 1）：

- 成员属性 hook 修好后读到的是身份信息：`member_platform=Steam`、
  `member_platform_account_id=76561198452005387`、`member_platform_user_name=steve376155`
  —— 证实成员属性只承载身份，不含“就绪”；
- `number_key22` 被读了 **13 次**，值一直是 `0`：客户端确实在轮询“是否开打”，
  而房主侧始终没把它置 1；
- `SearchLobby`（真正的搜索发起）只有 4 次，`number_key9` 被读 510 次 ——
  不是失控的搜索循环，而是房间 UI 在逐帧检查房间类型；
- 场景仍全程 `3`，`ready` 依旧 `0x1 → 0x20000001`；
- `lobby_members` 报 `no_handle`：**handle 偏移取错了**。

handle 的正确定位（`LobbyPlayFab::JoinLobby` 反汇编）：

```asm
0x143BC7B06  mov  rax, cs:qword_147D596B8     ; net manager (= g_ppPlayFabMgr)
0x143BC7B0D  mov  r13, [rax+18h]              ; holder
...
0x143BC7D8D  add  r13, 90h                    ; holder + 0x90 = PFLobbyHandle slot
```

即 `handle = *(netMgr + 0x18) + 0x90` 里的指针，不是 `LobbyPlayFab + 0x90`。
`.16` 已按这个改（并保留两个 fallback），同时把 lobby / party 状态变更的原始
结构体头（type + 48/64 字节）也 dump 出来，这样“成员加入”“开打”这类事件
不用猜枚举值直接看字节。

## 4. 候选假设（按可能性排序，全部可用探针证伪）

| # | 假设 | 若成立，`room_trace` / `lobby_probe` 应看到 | 证伪条件 |
| --- | --- | --- | --- |
| H1 | 出发指令走 Party 端点 P2P 消息，本机收到但状态机拒绝/丢弃 | `party_sc_hist[18]` 在「准备出发」后仍持续增长，而 `scene` 不变 | `18` 不增长 |
| H2 | 插件自身收尾逻辑（`CleanupAbortedQuestMatch` / `ClearPinnedQuestIfNeeded`）在 QuickMatch FSM 结束瞬间清掉任务上下文或 ready 位，出发因此缺参 | `room_trace` 里 `quest` 从任务 ID 掉回 `0`，或 `ready=0x0` 全程不置位 | `quest` 稳定保持任务 ID、`ready` 有变化 |
| H3 | 房主在等每个成员上报“就绪/已加载”，我方（伪造匹配）从未上报 → 房主不发出发指令 | `party_sc_hist` 与 `sc_total` 双双静止，`lobby_props` 无新变化 | 房主侧仍持续推送状态变更 |
| H4 | 满员判定依赖 lobby 属性（如 `number_key10`），本机读到的是旧值 → 本地认为没满 | `lobby_props` 里 `number_key10` 长期是加入时的旧值（如 1/2），不随房内人数变化 | `number_key10` 最终读到 4 |

H2 是最“可控”的一条：它是我们自己代码里唯一会写游戏状态的收尾路径，
一旦 trace 显示任务 ID 被清零，直接在插件里加一道守卫（`joinedLobby` 后不再 cleanup）即可。

## 5. 复现与取证步骤

1. 关掉游戏（DLL 被映射时无法覆盖）。
2. 安装新插件（会先备份游戏目录里的旧 DLL）：

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File tools\install_plugin.ps1
   ```

3. 开游戏，用浏览器加入一个任务匹配房间，等房满、UI 变成「准备出发」并卡住。
4. 另开一个窗口持续采样（卡住后多跑 30 秒再停，方便看“还在不在动”）：

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File tools\watch_room.ps1 -Watch -SaveDir docs\traces
   ```

5. 把 `docs\traces\` 里卡住前后那几份 `health_*.json` 留下（或直接贴 `watch_room` 的输出）。

## 6. 判读表（拿到数据后照这个走）

| 观察 | 结论 / 下一步 |
| --- | --- |
| `scene` 一直是 `3`，`room_trace` 不再新增 | 客户端压根没发起场景切换，卡在出发判定 |
| `sc_total` / `party_sc_total` 停止增长 | 对端不再发任何 lobby/party 状态变更 → 房主在等我们（我方没上报状态） |
| `party_sc_hist` 里 `18` 持续增长但 `scene` 不变 | P2P 消息还在收，是我方处理/校验丢弃 → 找 `PartyEndpointSendMessage` 对端的消息处理，补本地状态 |
| `party_sc_hist` 里没有 `18` | 出发指令没到本机 → 房主端未把我们算作有效成员（成员属性/端点注册） |
| `lobby_props` 里 `number_key10` 读到 4，`number_key22` 读到 1 | 房间数据已到、且房主已标记开打 → 卡点 100% 在本地出发流程 |
| `number_key22` 读到 0 / 读不到 | 房主没有真正开打（或该 key 不经 getter 暴露）→ 重点转向 P2P 消息 |
| `fsm` 稳定在 `state=3` 且 `err` 不为 0 | QuickMatch FSM 报错后停在“加入成功但未收尾” → 按 `err` 值分情况收尾 |
| `member_props` 只有 `member_platform_*` | 成员“就绪/加载完成”不走成员属性 → 只能靠 P2P 消息 |

## 7. 已排除 / 待验证

- 已排除：Party 连接、lobby 加入、Party RTT 采样（上一份报告已证实这条链路正常）。
- 已排除：本插件的 hook 在出发阶段写内存（`g_pinActive == false` 时 QM hook 只读）。
- 待验证：房主侧是否在等每个成员的“已加载”上报（若是，则本地必须真正完成一次
  任务场景加载，或伪造该上报）。
- 待验证：`number_key22` 的客户端消费路径（可能被 `PFLobbyGetSearchProperty` 以
  动态拼接的 key 读取，探针会直接显示出来）。

## 8. 最终结论（2026-12-04 晚）

**ReadyMgr（`qword_147131DE8`）与房间出发无关**，这一条是实测排除的：

| 场景 | ReadyMgr 前 32 字节 |
| --- | --- |
| 正常匹配、房主、2/4 房间 | 全 0（连占用位都没有） |
| 工具加入、4 人房 | slot0/1/2 有占用位（`flag 29`），我们 slot3 为空 |
| 手动 `/ready?all=1`（4 槽全置 `flag29+13`） | 全置上了，但 `scene` 仍是 3，**不出发** |

结论：`flag13/flag29` 只是玩家槽位状态的本地镜像，出发是**房主/网络侧驱动**的，
本地刷这张表不会触发场景切换。之前「补位后 UI 变准备完毕」是加入过程中的瞬时状态，属巧合。

其它确定的事实：

- 我们的加入请求本身是成功的（`LobbyPlayFab` `err=0`、`joining=0`、任务 ID 与房间
  `number_key12` 一致），Party 成员身份、成员身份属性读取（`member_platform_*`）都正常；
- 但 `number_key10`（房间人数）在多次实测中始终是 2 或 3，从未到 4；
- 客户端从未发起过场景切换请求（`scene` 恒为 3，而正常出发时是 `3 → 4 → 5 → 6`）。

即：**从外部加入的房间永远差一个人（我们自己没被计入成员数），房主侧不会触发出发。**

因此按产品决策，**任务匹配房间改为「仅查看」**：

- 列表里仍然显示，保留任务名、难度、人数、房主、会话 ID 等信息；
- 行内「加入」按钮替换为「仅查看」徽章，双击不再派发加入，详情面板给出说明；
- 真正的进入方式：在游戏内任务柜台选择同一任务后点「匹配」。
- 自由大厅的一键进程内加入保持不变。

## 9. 实测中修掉的两个真 bug

1. **残留任务覆盖**：加入新房间时若 `QuestManager+0x64C` 还有上个房间的任务，
   `AcceptQuest` 被跳过，导致「本地任务 ≠ 房间任务」。已改为
   `ClearQuest → AcceptQuest → 校验 → 必要时把 +0x64C 写 0 再 Accept`。
2. **成员属性 hook 参数错误（内存破坏）**：`PFLobbyGetMemberProperty` 是 4 参数
   `(lobby, member, key, out)`，早期按 3 参数转发会让 PlayFab 顺着残留 r9 写 8 字节。
   `.15` 起已修正；同时**移除了所有在未验证句柄上调用 PlayFab 接口的探测**（曾导致闪退）。


