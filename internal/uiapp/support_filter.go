package uiapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/gamedata"
	"gbfr-lobby-browser/internal/gamejoin"
)

// GhostBridge exposes optional support character filter endpoints on the bridge adapter.
type GhostBridge interface {
	GetGhostStatus(ctx context.Context) (gamejoin.GhostStatus, error)
	UpdateGhostConfig(ctx context.Context, cfg gamejoin.GhostConfig) (gamejoin.GhostStatus, error)
}

func (a *AppState) ghostClient() GhostBridge {
	if a.bridge == nil {
		return nil
	}
	gc, ok := a.bridge.(GhostBridge)
	if !ok {
		return nil
	}
	return gc
}

func (a *AppState) syncGhostConfigAsync(showToast bool) {
	gc := a.ghostClient()
	if gc == nil {
		a.ghostErr = "桥接适配器未实现支援筛选接口"
		return
	}
	cfg := gamejoin.GhostConfig{
		Enabled:         a.settings.SupportFilterEnabled,
		ExcludeCharas:   append([]string(nil), a.settings.SupportExcludeCharas...),
		ExcludeTraits:   append([]string(nil), a.settings.SupportExcludeTraits...),
		ExcludeSigils:   append([]string(nil), a.settings.SupportExcludeSigils...),
		MinMasteryLevel:   a.settings.SupportMinMasteryLevel,
		MinPower:          uint32(a.settings.SupportMinPower),
		QuestRankOverride: uint32(a.settings.SupportQuestRankOverride),
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		st, err := gc.UpdateGhostConfig(ctx, cfg)
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			if err != nil {
				a.ghostErr = err.Error()
			} else {
				a.ghostErr = ""
				a.ghostStatus = st
				a.ghostLoaded = true
				if showToast {
					a.ghostMsg = "已同步到游戏内插件"
				}
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) refreshGhostStatusAsync() {
	gc := a.ghostClient()
	if gc == nil {
		a.ghostErr = "桥接适配器未实现支援筛选接口"
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		st, err := gc.GetGhostStatus(ctx)
		if a.closed.Load() {
			return
		}
		a.runOnMain(func() {
			if err != nil {
				a.ghostErr = err.Error()
			} else {
				a.ghostErr = ""
				a.ghostStatus = st
				a.ghostLoaded = true
			}
			a.invalidate()
		})
	}()
}

func (a *AppState) toggleHashInSlice(list []string, rawHex string) []string {
	hx := gamedata.NormalizeHashHex(rawHex)
	if hx == "" {
		return list
	}
	out := make([]string, 0, len(list)+1)
	found := false
	for _, item := range list {
		norm := gamedata.NormalizeHashHex(item)
		if norm == hx {
			found = true
			continue
		}
		if norm != "" {
			out = append(out, norm)
		}
	}
	if !found {
		out = append(out, hx)
	}
	return out
}

func (a *AppState) hasHash(list []string, rawHex string) bool {
	hx := gamedata.NormalizeHashHex(rawHex)
	if hx == "" {
		return false
	}
	for _, item := range list {
		if gamedata.NormalizeHashHex(item) == hx {
			return true
		}
	}
	return false
}

func (a *AppState) supportFilterButtonLabel() string {
	total := len(a.settings.SupportExcludeCharas) +
		len(a.settings.SupportExcludeTraits) +
		len(a.settings.SupportExcludeSigils)
	if a.settings.SupportMinMasteryLevel > 0 {
		total++
	}
	if a.settings.SupportMinPower > 0 {
		total++
	}
	if a.settings.SupportQuestRankOverride > 0 {
		total++
	}
	if a.settings.SupportFilterEnabled && total > 0 {
		return fmt.Sprintf("支援筛选 (%d)", total)
	}
	if a.settings.SupportFilterEnabled {
		return "支援筛选 (开)"
	}
	return "支援筛选"
}

func (a *AppState) formatGhostReason(reason string) string {
	switch {
	case reason == "ok":
		return "已保留"
	case reason == "filter_disabled":
		return "未启用筛选"
	case reason == "empty_chara":
		return "空槽"
	case strings.HasPrefix(reason, "fallback_low_power:"):
		detail := strings.TrimPrefix(reason, "fallback_low_power:")
		return "保底保留(战力)：" + detail
	case strings.HasPrefix(reason, "fallback_low_mastery:"):
		detail := strings.TrimPrefix(reason, "fallback_low_mastery:")
		return "保底保留(专精)：" + detail
	case strings.HasPrefix(reason, "low_power:"):
		detail := strings.TrimPrefix(reason, "low_power:")
		return "战斗力不足：" + detail
	case strings.HasPrefix(reason, "low_mastery:"):
		detail := strings.TrimPrefix(reason, "low_mastery:")
		return "专精等级不足：" + detail
	case strings.HasPrefix(reason, "excluded_chara:"):
		hx := strings.TrimPrefix(reason, "excluded_chara:")
		return "排除角色：" + gamedata.SupportCharaName(hx)
	case strings.HasPrefix(reason, "excluded_trait:"):
		hx := strings.TrimPrefix(reason, "excluded_trait:")
		return "排除词条：" + gamedata.SupportTraitName(hx)
	case strings.HasPrefix(reason, "excluded_sigil:"):
		hx := strings.TrimPrefix(reason, "excluded_sigil:")
		return "排除因子：" + gamedata.SupportSigilName(hx)
	default:
		return reason
	}
}

func (a *AppState) renderSupportFilterModal(c *ui.Context) {
	ui.Modal(c, &a.supportFilterOpen, func() {
		winW, winH := c.Size()
		width := float32(720)
		if scaled := 680 * a.fontScale(); scaled > width {
			width = scaled
		}
		if width > 920 {
			width = 920
		}
		if winW > 160 && width > winW-64 {
			width = winW - 64
			if width < 320 {
				width = 320
			}
		}

		modalCol := ui.Column(c).Width(width).Padding(2, 4).Gap(10).Clip()
		if winH > 160 {
			maxH := winH - 72
			if maxH < 240 {
				maxH = 240
			}
			modalCol = modalCol.MaxHeight(maxH)
		}

		modalCol.Children(func() {
			// Header
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, "支援角色筛选（房主端）").FontSize(a.fontSize(3)).Bold().TextColor(ColGoldSoft).SingleLine().Ellipsis("…").MinWidth(0)
					ui.Text(c, "排除不想匹配的支援角色或携带特定因子词条的人机；空缺槽位自动回退为自己的 AI 队伍").FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				})
				if ui.Button(c, "刷新状态").Clicked() {
					a.ghostMsg = ""
					a.refreshGhostStatusAsync()
				}
				if ui.PrimaryButton(c, "同步到插件").Clicked() {
					a.ghostMsg = ""
					a.syncGhostConfigAsync(true)
				}
				if ui.Button(c, "关闭").Clicked() {
					a.supportFilterOpen = false
				}
			})

			ui.Box(c).Shrink(0).Height(1).Background(ColGoldDim)

			// Enable switch & bridge hook status
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(10).Wrap().Children(func() {
				enabled := a.settings.SupportFilterEnabled
				if ui.Switch(c, &enabled).Label("启用支援角色筛选").Changed() {
					a.settings.SupportFilterEnabled = enabled
					a.persistSettings()
					a.syncGhostConfigAsync(false)
				}
				ui.Text(c, "启用筛选").FontSize(a.fontSize(0)).Bold().TextColor(ColIvory)

				if a.ghostErr != "" {
					ui.Text(c, a.ghostErr).FontSize(a.fontSize(-1)).TextColor(ColErrText)
				} else if a.ghostLoaded {
					hookTxt := "本地过滤：未就绪"
					hookCol := ColPassText
					if a.ghostStatus.Hooked {
						hookTxt = "本地过滤：已就绪"
						hookCol = ColOpenText
					}
					srvTxt := "服务端排除：未就绪"
					if a.ghostStatus.ServerExclHooked {
						srvTxt = "服务端排除：已就绪"
					}
					qrTxt := "高阶池子：未就绪"
					if a.ghostStatus.QuestRankHooked {
						qrTxt = "高阶池子：已就绪"
					}
					ui.Textf(c, "%s · %s · %s · 统计 见%d / 留%d / 滤%d",
						hookTxt, srvTxt, qrTxt,
						a.ghostStatus.Stats.TotalSeen,
						a.ghostStatus.Stats.TotalKept,
						a.ghostStatus.Stats.TotalFiltered,
					).FontSize(a.fontSize(-1)).TextColor(hookCol)
					if a.ghostMsg != "" {
						ui.Text(c, a.ghostMsg).FontSize(a.fontSize(-1)).TextColor(ColOpenText)
					}
				} else {
					ui.Text(c, "未连接插件时配置仍会保存，游戏启动后自动同步").FontSize(a.fontSize(-1)).TextColor(ColSilver)
				}
			})

			ui.Scroll(c).Shrink(1).MinHeight(0).KeepScrollbars(true).Children(func() {
				ui.Column(c).Gap(14).Children(func() {
					// Section 1: Excluded Characters
					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Textf(c, "排除角色（已选 %d）", len(a.settings.SupportExcludeCharas)).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory).Grow(1)
							if len(a.settings.SupportExcludeCharas) > 0 && ui.Button(c, "清空角色").Clicked() {
								a.settings.SupportExcludeCharas = nil
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
						})
						ui.Text(c, "勾中的角色会同时写入服务端 exclusion_chara_ids（不占每批 20 个名额），并在本地兜底拦截。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, ch := range gamedata.SupportCharacters() {
								chCopy := ch
								excluded := a.hasHash(a.settings.SupportExcludeCharas, chCopy.Hash)
								var btn ui.Element
								if excluded {
									btn = ui.PrimaryButton(c, "✕ "+chCopy.Name)
								} else {
									btn = ui.Button(c, chCopy.Name)
								}
								if btn.Clicked() {
									a.settings.SupportExcludeCharas = a.toggleHashInSlice(a.settings.SupportExcludeCharas, chCopy.Hash)
									a.persistSettings()
									a.syncGhostConfigAsync(false)
								}
							}
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 2: Excluded Traits
					ui.Column(c).Gap(8).Children(func() {
						ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							ui.Textf(c, "排除因子词条（已选 %d）", len(a.settings.SupportExcludeTraits)).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory).Grow(1)
							if ui.Button(c, "预设：排除常见高危/负面").Clicked() {
								seen := make(map[string]struct{}, len(a.settings.SupportExcludeTraits))
								for _, hx := range a.settings.SupportExcludeTraits {
									if n := gamedata.NormalizeHashHex(hx); n != "" {
										seen[n] = struct{}{}
									}
								}
								for _, hx := range gamedata.RiskySupportTraits {
									seen[hx] = struct{}{}
								}
								merged := make([]string, 0, len(seen))
								for hx := range seen {
									merged = append(merged, hx)
								}
								a.settings.SupportExcludeTraits = merged
								a.settings.SupportFilterEnabled = true
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
							if len(a.settings.SupportExcludeTraits) > 0 && ui.Button(c, "清空词条").Clicked() {
								a.settings.SupportExcludeTraits = nil
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
						})
						ui.Text(c, "覆盖全部 13 个因子槽的主词条（经游戏原生因子表动态解析全等级）、固定副词条与随机副词条。").FontSize(a.fontSize(-1)).TextColor(ColSilver)

						if len(a.settings.SupportExcludeTraits) > 0 {
							ui.Row(c).Gap(6).Wrap().Children(func() {
								for _, hx := range append([]string(nil), a.settings.SupportExcludeTraits...) {
									hxCopy := hx
									label := "✕ " + gamedata.SupportTraitName(hxCopy)
									if ui.PrimaryButton(c, label).Clicked() {
										a.settings.SupportExcludeTraits = a.toggleHashInSlice(a.settings.SupportExcludeTraits, hxCopy)
										a.persistSettings()
										a.syncGhostConfigAsync(false)
									}
								}
							})
						}

						ui.TextInput(c, &a.supportTraitSearch).Placeholder("搜索因子词条中文 / 英文 / Hex（如：刀上舞、Glass、0xA8A3163B）")

						q := strings.ToLower(strings.TrimSpace(a.supportTraitSearch))
						shown := 0
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, tr := range gamedata.SupportTraits() {
								if q != "" {
									if !strings.Contains(strings.ToLower(tr.Name), q) &&
										!strings.Contains(strings.ToLower(tr.NameEN), q) &&
										!strings.Contains(strings.ToLower(tr.Hash), q) {
										continue
									}
								}
								trCopy := tr
								excluded := a.hasHash(a.settings.SupportExcludeTraits, trCopy.Hash)
								label := trCopy.Name
								if label == "" {
									label = trCopy.NameEN
								}
								var btn ui.Element
								if excluded {
									btn = ui.PrimaryButton(c, "✕ "+label)
								} else {
									btn = ui.Button(c, label)
								}
								if btn.Clicked() {
									a.settings.SupportExcludeTraits = a.toggleHashInSlice(a.settings.SupportExcludeTraits, trCopy.Hash)
									a.persistSettings()
									a.syncGhostConfigAsync(false)
								}
								shown++
								if q == "" && shown >= 60 {
									break
								}
							}
						})
						if q == "" && len(gamedata.SupportTraits()) > 60 {
							ui.Textf(c, "默认显示前 60 项（共 %d 项），输入关键词可搜索全部因子词条。", len(gamedata.SupportTraits())).FontSize(a.fontSize(-1)).TextColor(ColSilver)
						}
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 2.8: Minimum Mastery Level (MLv 1..55)
					ui.Column(c).Gap(8).Children(func() {
						curMin := a.settings.SupportMinMasteryLevel
						curLabel := "不限"
						if curMin > 0 {
							curLabel = fmt.Sprintf("≥ MLv %d", curMin)
						}
						ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							ui.Textf(c, "最低专精等级（当前：%s）", curLabel).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory).Grow(1)
							if curMin > 0 && ui.Button(c, "-1").Clicked() {
								a.settings.SupportMinMasteryLevel = curMin - 1
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
							if curMin < gamedata.MaxMasteryLevel && ui.Button(c, "+1").Clicked() {
								a.settings.SupportMinMasteryLevel = curMin + 1
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
						})
						ui.Text(c, "基于游戏内 master_exp（MSP）与 chara_master_exp.tbl 精确换算（1..55 级）；优先严格匹配，达标不足 3 名时会在角色与因子合格的候选中保底补足。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
						presets := []struct {
							label string
							level int
						}{
							{"不限", 0},
							{"≥30", 30},
							{"≥40", 40},
							{"≥50", 50},
							{"55(满)", 55},
						}
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, p := range presets {
								pCopy := p
								var btn ui.Element
								if curMin == pCopy.level {
									btn = ui.PrimaryButton(c, pCopy.label)
								} else {
									btn = ui.Button(c, pCopy.label)
								}
								if btn.Clicked() {
									a.settings.SupportMinMasteryLevel = pCopy.level
									if pCopy.level > 0 {
										a.settings.SupportFilterEnabled = true
									}
									a.persistSettings()
									a.syncGhostConfigAsync(false)
								}
							}
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 2.9: Minimum Power
					ui.Column(c).Gap(8).Children(func() {
						curPower := a.settings.SupportMinPower
						curPowerLabel := "不限"
						if curPower > 0 {
							curPowerLabel = fmt.Sprintf("≥ %d", curPower)
						}
						ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
							ui.Textf(c, "最低战斗力（当前：%s）", curPowerLabel).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory).Grow(1)
							if curPower > 0 && ui.Button(c, "-5000").Clicked() {
								next := curPower - 5000
								if next < 0 {
									next = 0
								}
								a.settings.SupportMinPower = next
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
							if curPower < 200000 && ui.Button(c, "+5000").Clicked() {
								next := curPower + 5000
								if next > 200000 {
									next = 200000
								}
								a.settings.SupportMinPower = next
								a.settings.SupportFilterEnabled = true
								a.persistSettings()
								a.syncGhostConfigAsync(false)
							}
						})
						ui.Text(c, "按候选原始战斗力（+0x40C）筛选；优先严格匹配，达标不足 3 名时会在角色与因子合格的候选中按最高战力保底补足，避免混入其他角色。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
						powerPresets := []struct {
							label string
							power int
						}{
							{"不限", 0},
							{"≥25000", 25000},
							{"≥35000", 35000},
							{"≥45000", 45000},
							{"≥50000", 50000},
						}
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, p := range powerPresets {
								pCopy := p
								var btn ui.Element
								if curPower == pCopy.power {
									btn = ui.PrimaryButton(c, pCopy.label)
								} else {
									btn = ui.Button(c, pCopy.label)
								}
								if btn.Clicked() {
									a.settings.SupportMinPower = pCopy.power
									if pCopy.power > 0 {
										a.settings.SupportFilterEnabled = true
									}
									a.persistSettings()
									a.syncGhostConfigAsync(false)
								}
							}
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 2.95: Force supporter/get_matching_list quest_rank pool
					ui.Column(c).Gap(8).Children(func() {
						curQR := a.settings.SupportQuestRankOverride
						curQRLabel := "跟随任务"
						if curQR > 0 {
							curQRLabel = fmt.Sprintf("强制 %d", curQR)
						}
						if a.ghostLoaded && a.ghostStatus.LastSentQuestRank >= 0 {
							curQRLabel += fmt.Sprintf("（最近：原 %d → 发 %d）", a.ghostStatus.LastOrigQuestRank, a.ghostStatus.LastSentQuestRank)
						}
						ui.Textf(c, "服务端匹配池阶位 quest_rank（当前：%s）", curQRLabel).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory)
						ui.Text(c, "低难度任务默认只返回低战力池（~3.8万）。强制指定高阶 quest_rank 可直接从最高池子匹配（2.0.2 最高 qrank=10 对应 API 值为 9，也可切 10 实测）。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
						qrPresets := []struct {
							label string
							rank  int
						}{
							{"跟随任务", 0},
							{"池位 9 (最高)", 9},
							{"池位 10", 10},
						}
						ui.Row(c).Gap(6).Wrap().Children(func() {
							for _, p := range qrPresets {
								pCopy := p
								var btn ui.Element
								if curQR == pCopy.rank {
									btn = ui.PrimaryButton(c, pCopy.label)
								} else {
									btn = ui.Button(c, pCopy.label)
								}
								if btn.Clicked() {
									a.settings.SupportQuestRankOverride = pCopy.rank
									if pCopy.rank > 0 {
										a.settings.SupportFilterEnabled = true
									}
									a.persistSettings()
									a.syncGhostConfigAsync(false)
								}
							}
						})
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 3: Recent candidates snapshot
					ui.Column(c).Gap(6).Children(func() {
						ui.Textf(c, "最近一批支援候选（%d 名）", len(a.ghostStatus.LastCandidates)).FontSize(a.fontSize(1)).Bold().TextColor(ColIvory)
						if len(a.ghostStatus.LastCandidates) == 0 {
							ui.Text(c, "尚未捕获到候选数据；当你作为房主触发「支援角色自动加入」匹配超时后，这里会列出全部 20 名候选及因子明细。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
						} else {
							for _, cand := range a.ghostStatus.LastCandidates {
								chName := gamedata.SupportCharaName(cand.CharaID)
								reasonText := a.formatGhostReason(cand.Reason)
								badgeCol := ColOpenText
								if !cand.Kept {
									badgeCol = ColLockText
								}
								mlv := cand.MasteryLevel
								if mlv <= 0 && cand.MasterExp > 0 {
									mlv = gamedata.SupportMasterLevelFromMSP(cand.MasterExp)
								}
								titleText := fmt.Sprintf("%s · %s", chName, cand.PlayerName)
								if cand.Power > 0 {
									titleText += fmt.Sprintf(" · 战力 %d", cand.Power)
								}
								if mlv > 0 {
									titleText += fmt.Sprintf(" · 专精 Lv.%d", mlv)
								}
								parts := make([]string, 0, len(cand.Sigils))
								for _, sl := range cand.Sigils {
									sn := gamedata.SupportSigilName(sl.Sigil)
									sec := gamedata.SupportTraitName(sl.SecondaryTrait)
									if sec != "" {
										parts = append(parts, fmt.Sprintf("%s/%s", sn, sec))
									} else if sn != "" {
										parts = append(parts, sn)
									}
								}
								ui.Column(c).Gap(2).Padding(6, 8).Background(ColPanelBg).Border(1, ColBorder).Children(func() {
									ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Text(c, titleText).FontSize(a.fontSize(0)).Bold().TextColor(ColIvory).Grow(1)
										ui.Text(c, reasonText).FontSize(a.fontSize(-1)).Bold().TextColor(badgeCol)
									})
									if len(parts) > 0 {
										ui.Text(c, "因子："+strings.Join(parts, "  |  ")).FontSize(a.fontSize(-1)).TextColor(ColSilver)
									}
								})
							}
						}
					})

					ui.Box(c).Height(1).Background(ColBorder)

					// Section 4: Future custom support builder hook note
					ui.Text(c, "预留扩展：插件已内置 POST /ghost/custom 接口（支持最多 3 名 0x508 字节自定义构造支援角色），后续可直接接入配装编辑器。").FontSize(a.fontSize(-1)).TextColor(ColSilver)
				})
			})
		})
	})
}
