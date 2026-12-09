# 任务匹配房间加入 → 卡加载界面 排查报告

> 目标：GBFR 大厅浏览器的「任务匹配」房间一键加入
> 现象：点击加入后停在加载界面；稍后能在房间/网络里看到房内玩家，但永远进不了房间
> 版本：granblue_fantasy_relink.exe（2026-12-03，IDA 库 `granblue_fantasy_relink.exe.i64`）

## 1. 结论（TL;DR）

卡加载不是网络问题，而是**加入请求的“房间类型 / 任务 ID”语义没有传给游戏**：

1. 客户端确实成功加入了 PlayFab Lobby，并据此连上了 PlayFab Party 网络 —— 所以延迟一会儿能看到房内玩家（`/party` 里也有 peer）。
2. 但游戏内部的 `hw::network::LobbyPlayFab` 在 Lobby 数据回来时，会用**加入请求里携带的期望值**校验房间数据：
   - `number_key9`（是否任务匹配）必须等于请求里的 `isQuestMatch`；
   - 请求里 quest id 非 0 时，`number_key12`（任务 ID）必须与之相等。
3. 只要不一致，`LobbyPlayFab` 只把内部错误码写成 `34`（`this+0x14`）就收尾返回，**不向上层派发“加入失败”事件**；上层 UI 就一直停在“加入中/加载”界面。
4. 旧补丁（commit a155d3a）本想把 `isQuestMatch` 补成 1，但匹配条件写错（拿 PlayFab `ConnectionString` 去比对请求里的 **PlayFab LobbyId**），实际从未命中；即使命中，它还把 quest id 写成 `0`，丢掉任务上下文。

## 2. 逆向证据

### 2.1 加入函数：`hw::network::LobbyPlayFab::JoinLobby`

- 地址：RVA `0x3BC7AB0`（IDB 静态地址 `0x143BC7AB0`）
- 归属：`.rdata` 中该函数指针位于 RTTI 虚表 `0x14621AB98`（类名 `.?AVLobbyPlayFab@network@hw@@`）**槽位 10**（`0x14621ABE8`）
- 关键反编译片段（Hex-Rays 摘要）：

```c
__int64 __fastcall sub_143BC7AB0(LobbyPlayFab *this, JoinLobbyRequest *req) {
  if (this->joining /* +0x222 */) return 4;
  if (!req->lobbyHandle /* +0x30 */) return 4;
  ...
  if (this->lobbySlotVector 里已存在该 lobby) return 19;
  ...
  v30 = PFMultiplayerJoinLobby(g_pf, this->lobby /* +0x90 */,
                               req->lobbyId /* std::string @ +0x20 */, &memberProps, ...);
  if (v30 < 0) { this->result = map_error(v30); return err; }
  if (req->isQuestMatch /* +0x61 */) (*(this->questMgr /* +0x210 */))->vfunc_0x38();
  this->isQuestMatch /* +0x219 */ = req->isQuestMatch;
  v33 = req->questId /* +0x64 */;
  if (!(v33 & 0xF00000)) v33 = 0;          // 非法 quest id 归零
  this->questId /* +0x21C */ = v33;
  copy(req->lobbyId, this->joinedLobbyId /* +0x1D8 */);
  this->joining /* +0x222 */ = 1;
}
```

请求结构体（调用约定：`rcx=this`, `rdx=req`）：

| 偏移 | 类型 | 含义 |
| --- | --- | --- |
| `+0x20` | `std::string` | PlayFab LobbyId，直接作为 `PFMultiplayerJoinLobby` 的 lobbyId |
| `+0x30` | `void*` | lobby handle（非空校验） |
| `+0x61` | `u8` | `isQuestMatch` |
| `+0x64` | `u32` | quest id（必须满足 `(id & 0xF00000) != 0`，即 `0x10xxxx`~`0xF0xxxx`；GBFR 任务 ID 形如 `0x407320`） |

### 2.2 Lobby 数据回来后的校验：`sub_143BD10F0`

- RVA `0x3BD10F0`，由主循环 `sub_140256FB0` 在 lobby 状态变更分支调用（`0x140257EB2`）
- 入口即把请求里保存的期望值取出来并清空：

```asm
143bd1113  mov  r14, rdx            ; state change
143bd1116  mov  r13, [rcx+8]        ; LobbyPlayFab*
143bd111a  mov  byte [r13+222h], 0  ; 清 joining
143bd1122  movzx edx, byte [r13+219h]   ; 期望 isQuestMatch
143bd112c  mov  ecx, [r13+21Ch]         ; 期望 questId
143bd1133  mov  byte [r13+219h], 0
143bd1148  mov  dword [r13+21Ch], 0
143bd1145  cmovz esi, eax               ; 非任务房间 → 4，任务房间 → 0x12
143bd1153  mov  [r13+14h], esi          ; this->result
```

- 校验 1（`0x143BD234A`）：`number_key9 == 1` 与期望 `isQuestMatch` 不一致 → `this+0x14 = 34` 并直接退出：

```c
if (parsed && v291 != (number_key9 == 1)) { *(DWORD*)(this+20) = 34; goto done; }
```

- 校验 2（`0x143BD26D8`）：期望 quest id 非 0 且 `number_key12 != 期望值` → 直接退出（不派发失败事件）。

### 2.3 游戏自己的任务房间搜索条件（`sub_143BDAEA0`）

构造 OData filter：`number_key9 eq 1`、`number_key12 eq <questId>`、`number_key22 eq 0`，即任务房间是按 quest id 精确检索并加入的，quest id 必须随请求一起带过去。

### 2.4 为什么“能看到玩家”

`PFMultiplayerJoinLobby` 成功后，lobby 的 `ConnectionString`（Party 网络描述符）就可用，游戏随即加入 Party 网络；Party 与本地的 lobby 数据校验是两条独立链路。校验失败只影响“进房状态机”，不影响 Party 端点，因此同伴（peer）可见、RTT 也有，但场景加载不结束。

## 3. 旧补丁的三个缺陷

1. **匹配条件错误**：`HookedJoinLobbyMethod` 用 `g_pendingConnStr`（PlayFab `ConnectionString`，形如 `1.0.0;...` 的 Party 描述符）去比对 `req+0x20`（PlayFab LobbyId，GUID）。两者永不相等 → `isQuestMatch` 补丁从未生效。
2. **即使命中也被写坏**：`req+0x64` 被写成 `0`，游戏侧 `questId` 归零，断开任务上下文（且跳过了 `number_key12` 一致性校验）。
3. **缺少可观测性**：插件没有暴露 hook 是否命中、改写了什么，导致问题只能靠猜。

## 4. 已实施的修复

### 4.1 插件（`plugin/gbfr_join_bridge.cpp`）

- `POST /join` 新增 `lobby_id`、`quest_id` 字段解析（`ExtractJsonUIntField`）。
- hook 匹配顺序改为：`lobby_id` → `session_id` → `connection_string`；都不匹配时在挂起窗口内（>1s 剩余）做 `loose` 兜底（游戏可能先把邀请 session id 换成 PlayFab LobbyId 再调用 JoinLobby）。
- 命中后写入 `req+0x61 = 1`、`req+0x64 = quest_id`（不再写 0）。
- `GET /health` 新增 `quest_join` 诊断对象：

```json
"quest_join": {
  "lobby_id": "…",           // hook 看到的 req+0x20
  "match": "strict|loose|none",
  "patched": true,
  "flag_before": 0, "flag_after": 1,
  "quest_before": 0, "quest_after": 4223776,
  "lp_err": 0, "lp_is_quest": 1, "lp_quest": 4223776, "lp_joining": 1
}
```

`lp_*` 直接读 `LobbyPlayFab` 实例：`+0x14` 结果码、`+0x219` isQuestMatch、`+0x21C` questId、`+0x222` joining。

### 4.2 客户端（Go）

- `gamejoin.JoinRequest` 增加 `QuestID`；`uiapp.JoinTarget` 增加 `QuestID`；`main.go` 透传。
- 恢复任务匹配房间：默认 `roomMode = 0`（全部），`ApplyFilters` 按 `roomMode` 过滤（1=仅任务 / 2=仅自由），过滤栏文案改为「全部房间（含任务匹配）」。
- `joinLobby` 不再拦截任务房间，Toast 显示任务名。
- 单测同步更新（`internal/uiapp/app_test.go`），`go test ./...` 全绿。

### 4.3 构建产物

```
plugin/xinput9_1_0.dll      614819 B   （= gbfr_join_bridge.dll，g++ 13.2 重建）
gbfr-lobby-browser.exe      21119488 B （go build）
*.bak 为修改前备份
```

## 5. 验证步骤

### 5.1 插件自检（最快）

先确认游戏目录 `Granblue Fantasy Relink\xinput9_1_0.dll` 已是新构建（618857 B，`build 2026-12-04.2`）。**DLL 已加载进进程后覆盖文件不会生效，必须退出游戏重进。**

在浏览器里加入一个任务房间，然后：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File tools\verify_quest_join.ps1
# 或持续观察：
powershell -NoProfile -ExecutionPolicy Bypass -File tools\verify_quest_join.ps1 -Watch
```

判读顺序：

| 观察 | 含义 / 下一步 |
| --- | --- |
| 没有 `build` 字段 | 进程里还是旧 DLL → 重启游戏 |
| `hook_hits = 0` 且 `last_join_request.ok = true` | 这条加入路径**不经过** `LobbyPlayFab::JoinLobby`，需换 hook 点（例如 `PFMultiplayerJoinLobby` 或上层按 session 加入的函数） |
| `patched=false`、`match=none` | hook 命中但 id 不匹配且超出 loose 窗口 → 调大 TTL / 改匹配字段 |
| `lp_err = 34` | 游戏判定 lobby 数据与请求不一致 → `quest_after` 必须等于房间 `number_key12` |
| `patched=true`、`lp_err=0`、`lp_joining=1` 长期不变 | 补丁已生效，卡在等 lobby 数据（对应你看到的“Party 已连、加载不结束”） |
| `patched=true`、`lp_err=0`、`lp_joining=0` | 加入流程走完 |

### 5.2 Cheat Engine（动态确认）

游戏 exe 开了 ASLR，用 `模块基址 + RVA` 或 AOB：

- JoinLobby 入口：RVA `0x3BC7AB0`
  AOB：`55 41 57 41 56 41 55 41 54 56 57 53 48 81 EC 38 01 00 00`
- Lobby 数据校验：RVA `0x3BD10F0`
  AOB：`55 41 57 41 56 41 55 41 54 56 57 53 48 81 EC E8 00 00 00`

在 JoinLobby 命中时观察：

| 表达式 | 含义 |
| --- | --- |
| `RCX` | `LobbyPlayFab*` |
| `RDX` | 加入请求结构 |
| `readPointer(RDX+20)` / `readString(...)` | PlayFab LobbyId |
| `byte [RDX+61]` | isQuestMatch |
| `dword [RDX+64]` | quest id |
| `dword [RCX+14]` | 结果/错误码（34 = lobby 数据与请求不一致） |
| `byte [RCX+219]` | 游戏侧保存的 isQuestMatch |
| `dword [RCX+21C]` | 游戏侧保存的 quest id |
| `byte [RCX+222]` | 是否处于 join 进行中 |

对照实验：先手动加入一个自由房间记录 `req+0x20` 的形态，再加入任务房间，确认 `+0x61/+0x64` 是否被改写。

### 5.3 Reqable（协议层确认）

PlayFab Lobby/Multiplayer 走 `wss://<titleid>.playfabapi.com` 长连接：

1. 打开 Reqable 的 WebSocket 抓包，过滤 `playfabapi.com`；
2. 加入任务房间时查看 `JoinLobby` 请求的 lobbyId，以及 `FindLobbies` 返回里该 lobby 的 `SearchData`：
   - `number_key9 = 1`（任务房间）
   - `number_key12 = <questId>`（十进制字符串，必须等于 `quest_after`）
   - `number_key22 = 0`（未开始）
3. 若 `JoinLobby` 的 lobbyId 与会话 id 不一致，说明游戏内部做了 id 翻译 —— 这是 `loose` 兜底存在的理由。

### 5.4 IDA（复核）

- `0x143BC7AB0`：JoinLobby（vtable 槽 10）
- `0x143BD10F0`：Lobby 数据校验 / 建队（`number_key9` @ `0x143BD234A`，错误 34 @ `0x143BD2570`，quest 校验 @ `0x143BD26D8`）
- `0x143BDAEA0`：任务房间 OData 过滤构造

## 6. 最终结论（2026-12-04 更新）

实测数据把链路钉死了：

1. 浏览器/插件发出的 `JoinLobby` 在游戏侧**完全成功**：`strict` 命中、`flag 0→1`、`quest 0→4240148`，
   `LobbyPlayFab` 轨迹为 `err=-1(joining=1)` → `err=0(joining=0)`，中间不出现 `34/4/22`。
   （`18` 是 `sub_143BD10F0` 内部同步写入后立刻被末尾 `v7=0` 覆盖，采样抓不到，属正常。）
2. 玩家在柜台做一次正常匹配时，PlayFab 层表现为 `FindLobbies` 轮询（实测 12 次）+ 匹配到后 `JoinLobby`（1 次），
   `PFMultiplayerCreateMatchmakingTicket` 调用数为 0 —— **GBFR 的任务匹配是「搜索 + 加入」，不是 ticket**。
3. 结合“正常任务匹配必须先柜台选任务、开启搜索”：

> **客户端只有在本地发起过该任务的匹配搜索时，才具备进入任务房间的上下文。**
> 仅靠 `JoinLobby` 只会成为 lobby member：Party 连上（能看到同伴）、lobby 收尾 `err=0`，但任务场景永不加载。

因此「浏览器直接一键进任务房间」在现有入口下无法实现；要硬做等于在游戏里伪造一次匹配会话，稳定性和风险都不划算。

### 6.1 已移除的高风险 hook

为观测 PlayFab 调用，曾用通用 7 参数原型 hook `PFMultiplayerFindLobbies` / `PFMultiplayerJoinLobby` /
`PFMultiplayerCreateMatchmakingTicket`。PlayFab Multiplayer 1.8 的参数布局与之不符，转发后栈参数错位，
导致游戏崩溃：

```
出错模块：PlayFabMultiplayerWin.dll  偏移 0x71e77  异常 0xc0000005
```

已全部移除（build `2026-12-04.6`），只保留只读的 `LobbyPlayFab` 采样，游戏不再崩溃。

### 6.2 当前产品行为

- **自由房间**：一键进程内加入（不变）。
- **任务匹配房间**：点击「加入」→ 复制「任务名 (#HEX) · 房主」并切回游戏，提示到任务柜台选择同一任务后点搜索。
  这是唯一不卡加载的合法路径。

