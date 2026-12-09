package uiapp

import (
	"crypto/hmac"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/playfab"
)

type passwordModalAction uint8

const (
	passwordActionJoin passwordModalAction = iota
	passwordActionCopy
)

func (a *AppState) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	return time.Now()
}

func (a *AppState) isLobbyPasswordVerified(lb playfab.Lobby) bool {
	if !lb.HasPassword {
		return true
	}
	tok, ok := lb.PasswordToken()
	if !ok || lb.LobbyID == "" {
		return false
	}
	saved, exists := a.verifiedPasswords[lb.LobbyID]
	return exists && hmac.Equal(saved[:], tok[:])
}

func (a *AppState) markLobbyPasswordVerified(lb playfab.Lobby) {
	tok, ok := lb.PasswordToken()
	if !ok || lb.LobbyID == "" {
		return
	}
	if a.verifiedPasswords == nil {
		a.verifiedPasswords = make(map[string][32]byte)
	}
	a.verifiedPasswords[lb.LobbyID] = tok
}

func (a *AppState) pruneVerifiedPasswords() {
	if len(a.verifiedPasswords) == 0 {
		return
	}
	keep := make(map[string]struct{}, len(a.allLobbies)+1)
	for _, lb := range a.allLobbies {
		if lb.LobbyID != "" {
			keep[lb.LobbyID] = struct{}{}
		}
	}
	if a.pwModalOpen && a.pwModalLobby.LobbyID != "" {
		keep[a.pwModalLobby.LobbyID] = struct{}{}
	}
	for id := range a.verifiedPasswords {
		if _, ok := keep[id]; !ok {
			delete(a.verifiedPasswords, id)
		}
	}
}

func (a *AppState) findLobbyByID(lobbyID string) (playfab.Lobby, bool) {
	if lobbyID == "" {
		return playfab.Lobby{}, false
	}
	for _, lb := range a.allLobbies {
		if lb.LobbyID == lobbyID {
			return lb, true
		}
	}
	return playfab.Lobby{}, false
}

func (a *AppState) openPasswordModal(lb playfab.Lobby, action passwordModalAction) {
	a.pwModalOpen = true
	a.pwModalLobby = lb
	a.pwModalAction = action
	a.pwInput = ""
	a.pwShowPlain = false
	a.pwErrText = ""
}

func (a *AppState) closePasswordModal() {
	a.pwModalOpen = false
	a.pwInput = ""
	a.pwShowPlain = false
	a.pwErrText = ""
}

func (a *AppState) passwordLockoutSeconds() int {
	if a.pwLockUntil.IsZero() {
		return 0
	}
	rem := a.pwLockUntil.Sub(a.now())
	if rem <= 0 {
		return 0
	}
	return int(math.Ceil(rem.Seconds()))
}

func (a *AppState) submitPasswordModal(c *ui.Context) {
	if a.passwordLockoutSeconds() > 0 {
		return
	}
	if strings.TrimSpace(a.pwInput) == "" {
		a.pwErrText = "请输入房间密码"
		return
	}

	target := a.pwModalLobby
	if latest, ok := a.findLobbyByID(target.LobbyID); ok {
		target = latest
	}

	if !target.VerifyPassword(a.pwInput) {
		a.pwFailCount++
		if a.pwFailCount >= 5 {
			shift := a.pwFailCount - 5
			if shift > 3 {
				shift = 3
			}
			dur := (5 * time.Second) << shift
			if dur > 30*time.Second {
				dur = 30 * time.Second
			}
			a.pwLockUntil = a.now().Add(dur)
			a.pwErrText = fmt.Sprintf("密码错误次数过多，请等待 %d 秒后再试", int(dur.Seconds()))
		} else {
			a.pwErrText = "密码错误，请确认后重新输入"
		}
		return
	}

	action := a.pwModalAction
	a.markLobbyPasswordVerified(target)
	a.pwFailCount = 0
	a.pwLockUntil = time.Time{}
	a.closePasswordModal()

	switch action {
	case passwordActionCopy:
		a.copySession(c, target)
	default:
		a.joinLobby(c, target)
	}
}

func (a *AppState) renderPasswordModal(c *ui.Context) {
	ui.Modal(c, &a.pwModalOpen, func() {
		winW, winH := c.Size()
		width := float32(440)
		if scaled := 420 * a.fontScale(); scaled > width {
			width = scaled
		}
		if width > 580 {
			width = 580
		}
		if winW > 160 && width > winW-84 {
			width = winW - 84
			if width < 240 {
				width = 240
			}
		}

		target := a.pwModalLobby
		if latest, ok := a.findLobbyByID(target.LobbyID); ok {
			target = latest
		}

		lockSec := a.passwordLockoutSeconds()
		if lockSec > 0 {
			c.After(250 * time.Millisecond)
		}

		modalCol := ui.Column(c).Width(width).Padding(2, 4).Gap(10).Clip()
		if winH > 160 {
			maxH := winH - 84
			if maxH < 180 {
				maxH = 180
			}
			modalCol = modalCol.MaxHeight(maxH)
		}

		modalCol.Children(func() {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, "房间密码验证").FontSize(a.fontSize(3)).Bold().TextColor(ColGoldSoft).SingleLine().Ellipsis("…").MinWidth(0)
					ui.Text(c, "该房间受密码保护，请输入正确密码后继续").FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
				})
				if ui.Button(c, "关闭").Clicked() {
					a.closePasswordModal()
				}
			})

			ui.Box(c).Shrink(0).Height(1).Background(ColGoldDim)

			var submitted bool
			ui.Scroll(c).Shrink(1).MinHeight(0).KeepScrollbars(true).Children(func() {
				ui.Column(c).Gap(10).Children(func() {
					ui.Box(c).Background(ColHeaderBg).Border(1, ColBorder).Radius(6).Padding(8, 10).Children(func() {
						ui.Column(c).Gap(4).Children(func() {
							ui.Text(c, target.QuestName).FontSize(a.fontSize(0)).Bold().TextColor(ColIvory).SingleLine().Ellipsis("…").MinWidth(0)
							ui.Textf(c, "房主: %s (%s)", target.LeaderName, target.PlatformLabel).
								FontSize(a.fontSize(-1)).TextColor(ColSilver).SingleLine().Ellipsis("…").MinWidth(0)
						})
					})

					inp := ui.TextInput(c, &a.pwInput).
						Placeholder("请输入房间密码…").
						Label("房间密码").
						MaxLength(32).
						AutoFocus().
						Disabled(lockSec > 0).
						FillWidth()
					if !a.pwShowPlain {
						inp = inp.Password()
					}
					if inp.Changed() && a.pwErrText != "" {
						a.pwErrText = ""
					}
					submitted = inp.Submitted()

					ui.Row(c).AlignItems(ui.Center).Children(func() {
						ui.Checkbox(c, &a.pwShowPlain, "显示密码")
					})

					if lockSec > 0 || a.pwErrText != "" {
						msg := a.pwErrText
						if lockSec > 0 {
							msg = fmt.Sprintf("密码错误次数过多，请等待 %d 秒后再试", lockSec)
						}
						ui.Box(c).Background(ColErrBg).Border(1, ColErrBorder).Radius(6).Padding(8, 10).Children(func() {
							ui.Text(c, msg).FontSize(a.fontSize(-1)).TextColor(ColErrText)
						})
					}
				})
			})

			confirmLabel := "验证并加入"
			if a.pwModalAction == passwordActionCopy {
				confirmLabel = "验证并复制"
			}
			ui.Row(c).Shrink(0).Justify(ui.End).Gap(8).AlignItems(ui.Center).Children(func() {
				if ui.Button(c, "取消").Clicked() {
					a.closePasswordModal()
				}
				if ui.PrimaryButton(c, confirmLabel).Disabled(lockSec > 0).Clicked() || submitted {
					a.submitPasswordModal(c)
				}
			})
		})
	})

	if !a.pwModalOpen && (a.pwInput != "" || a.pwErrText != "" || a.pwShowPlain) {
		a.pwInput = ""
		a.pwErrText = ""
		a.pwShowPlain = false
	}
}
