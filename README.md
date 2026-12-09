<div align="center">
  <img src="assets/icon.png" alt="GBFR Lobby Browser Logo" width="136" height="136" />
  <h1>GBFR 联机大厅搜索器</h1>
  <p><strong>Granblue Fantasy: Relink — 全服实时房间检索、一键进房与小队延迟悬浮窗工具</strong></p>
</div>

---

## 简介

**GBFR Lobby Browser** 是专为《碧蓝幻想 Relink》（*Granblue Fantasy: Relink*）打造的 Windows 单文件桌面联机辅助工具。通过本地 Steam 登录态实时查询全服联机房间列表，让你无需在游戏内反复盲搜即可直观筛选任务、查看队长与房间状态，并支持一键直连进房与小队网络延迟监控。

## 核心功能

- **全服实时房间检索与多维筛选**：支持浏览**任务匹配房**与**自由大厅**，可按任务名称、会话 ID、11 档难度（`EASY` ～ `PROUD` / `CHAOS` ～ `INFINITY`）、地区、跨平台来源（Steam / PS5 / PS4 / Switch 2）、空位与密码状态快速过滤、排序及 `30s` 自动刷新。
- **单文件内嵌插件 & 一键进房**：内置伴生桥接模块（自动部署与热加载，无需手动拷贝 DLL），在列表点击 **「加入」** 即可直接触发游戏进房；同时支持密码房间校验与会话 ID 一键复制。
- **小队网络延迟置顶悬浮窗**：实时展示当前联机服务器区域、直连/中继类型以及队伍成员的平台与 RTT 延迟（`ms`），支持文字与背景透明度独立调节。

## 快速使用

1. 启动并登录 **Steam 客户端**。
2. 运行 `gbfr-lobby-browser.exe`，即可实时刷新、筛选全服房间列表或复制房间会话 ID。
3. 启动《碧蓝幻想 Relink》进入游戏后，工具会自动连接内置桥接插件；待顶栏插件状态就绪后，点击目标房间的 **「加入」** 即可直连入房，也可在右上角 **「设置」** 中开启游戏内延迟悬浮窗。

## 从源码构建

环境要求：Windows 10 / 11 (x64)、Go 1.27+（若需重新编译 C++ 伴生插件 `plugin/` 或图标资源 `.syso`，需安装 MinGW-w64 `g++` / `windres`）。

```bat
:: 一键构建单文件无黑框程序 gbfr-lobby-browser.exe
build.bat

:: 运行单元测试
go test ./...
```
