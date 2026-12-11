package uiapp

import (
	"github.com/egoist/mygo/ui"

	"gbfr-lobby-browser/internal/config"
)

// Granblue Fantasy: Relink inspired color palette (Celestial Deep Navy + Antique Gold + Ivory).
var (
	ColWindowBg  = ui.Hex("#0D1726")
	ColHeaderBg  = ui.Hex("#09111E")
	ColPanelBg   = ui.Hex("#132034")
	ColCardBg    = ui.Hex("#16253C")
	ColOverlayBg     = ui.RGBA(11, 20, 36, 0.94)
	ColOverlayBaseBg = ui.RGB(11, 20, 36)
	ColBorder        = ui.Hex("#394F70")

	ColGold     = ui.Hex("#D4AF5A")
	ColGoldSoft = ui.Hex("#E7C776")
	ColGoldDim  = ui.Hex("#7D6635")
	ColIvory    = ui.Hex("#F3EFE6")
	ColSilver   = ui.Hex("#93AAC7")
	ColAzure    = ui.Hex("#5EB5F7")

	ColOpenBg      = ui.Hex("#163C2E")
	ColOpenText    = ui.Hex("#58D69B")
	ColSupportBg   = ui.Hex("#163848")
	ColSupportText = ui.Hex("#63CEF5")
	ColLockBg      = ui.Hex("#3E1F25")
	ColLockText    = ui.Hex("#F08A8A")
	ColPassBg      = ui.Hex("#3D3118")
	ColPassText    = ui.Hex("#E8C168")

	ColSteamBg   = ui.Hex("#17324D")
	ColSteamText = ui.Hex("#7CC7FF")
	ColPS5Bg     = ui.Hex("#1E2B57")
	ColPS5Text   = ui.Hex("#9EB6FF")
	ColPS4Bg      = ui.Hex("#232B47")
	ColPS4Text    = ui.Hex("#A3B4E8")
	ColSwitchBg   = ui.Hex("#4A1E24")
	ColSwitchText = ui.Hex("#FF9E9E")

	ColTypeQuestBg   = ui.Hex("#273046")
	ColTypeQuestText = ui.Hex("#D9E4F5")
	ColTypeFreeBg    = ui.Hex("#2E2844")
	ColTypeFreeText  = ui.Hex("#CBB8F5")

	ColRankInfinityBg   = ui.Hex("#48220E")
	ColRankInfinityText = ui.Hex("#FF8F3D")
	ColRankChaosBg      = ui.Hex("#381F4A")
	ColRankChaosText    = ui.Hex("#E7A6FF")
	ColRankProudBg      = ui.Hex("#352645")
	ColRankProudText    = ui.Hex("#E4C8F5")
	ColRankManiacBg     = ui.Hex("#3F1E26")
	ColRankManiacTxt    = ui.Hex("#F2828F")
	ColRankExtremeBg    = ui.Hex("#27244A")
	ColRankExtremeText  = ui.Hex("#C4B7F7")
	ColRankVeryHardBg   = ui.Hex("#3E251D")
	ColRankVeryHardText = ui.Hex("#F29F80")
	ColRankHardBg       = ui.Hex("#383418")
	ColRankHardText     = ui.Hex("#E6DC85")
	ColRankNormalBg     = ui.Hex("#173827")
	ColRankNormalText   = ui.Hex("#98E6A8")
	ColRankEasyBg       = ui.Hex("#183142")
	ColRankEasyText     = ui.Hex("#9CD0EA")
	ColRankHighBg       = ui.Hex("#1B364D")
	ColRankHighText     = ui.Hex("#8CCDF7")
	ColRankNormBg       = ui.Hex("#223246")
	ColRankNormText     = ui.Hex("#B8C7DB")

	ColErrBg     = ui.Hex("#2E171B")
	ColErrBorder = ui.Hex("#8A3840")
	ColErrText   = ui.Hex("#FFB3B3")
)

// GBFRTheme returns a customized dark ui.Theme styled after Granblue Fantasy: Relink.
func GBFRTheme() *ui.Theme {
	return GBFRThemeWithFontSize(config.DefaultFontSize)
}

// GBFRThemeWithFontSize returns a GBFR dark theme configured with a clamped base font size.
func GBFRThemeWithFontSize(fontSize float64) *ui.Theme {
	if fontSize == 0 {
		fontSize = config.DefaultFontSize
	}
	fontSize = config.ClampFontSize(fontSize)

	t := ui.DarkTheme()
	t.Dark = true
	t.Background = ColWindowBg
	t.Surface = ColCardBg
	t.SurfaceHover = ui.Hex("#1F3352")
	t.SurfacePressed = ui.Hex("#284268")
	t.Border = ColBorder
	t.Text = ColIvory
	t.TextMuted = ColSilver
	t.Accent = ColGold
	t.AccentHover = ColGoldSoft
	t.AccentPressed = ui.Hex("#B58E3B")
	t.AccentText = ui.Hex("#111824")
	t.InactiveAccent = ui.Hex("#A88B49")
	t.Focus = ColAzure
	t.Success = ui.Hex("#4DC48B")
	t.Warning = ui.Hex("#E8B04A")
	t.Danger = ui.Hex("#E05A5A")
	t.Selection = ui.RGBA(212, 175, 90, 0.25)
	t.Inverse = ColGoldSoft
	t.InverseText = ui.Hex("#111824")
	t.Scrollbar = ui.RGBA(147, 170, 199, 0.45)
	t.Radius = 6
	t.Spacing = 4
	t.FontSize = float32(fontSize)
	return t
}

// GBFROverlayTheme returns a transparent-root overlay theme whose text and background
// alpha channels are scaled independently for per-pixel composition.
func GBFROverlayTheme(fontSize, textOpacity, bgOpacity float64) *ui.Theme {
	t := GBFRThemeWithFontSize(fontSize)
	textAlpha := float32(config.ClampOverlayTextOpacity(textOpacity))
	bgAlpha := float32(config.ClampOverlayBgOpacity(bgOpacity))
	hoverAlpha := bgAlpha
	if hoverAlpha < 0.22 {
		hoverAlpha = 0.22
	}
	pressAlpha := bgAlpha
	if pressAlpha < 0.32 {
		pressAlpha = 0.32
	}

	t.Background = ui.Transparent
	t.Surface = ColCardBg.Alpha(bgAlpha)
	t.SurfaceHover = ui.Hex("#1F3352").Alpha(hoverAlpha)
	t.SurfacePressed = ui.Hex("#284268").Alpha(pressAlpha)
	t.Border = ColBorder.Alpha(bgAlpha)
	t.Text = ColIvory.Alpha(textAlpha)
	t.TextMuted = ColSilver.Alpha(textAlpha)
	t.Accent = ColGold.Alpha(textAlpha)
	t.AccentHover = ColGoldSoft.Alpha(textAlpha)
	t.Scrollbar = ui.RGBA(147, 170, 199, 0.45*textAlpha)
	return t
}

// RowHeightForFontSize computes proportional table row height for a given font size.
func RowHeightForFontSize(sz float64) float32 {
	if sz == 0 {
		sz = config.DefaultFontSize
	}
	sz = config.ClampFontSize(sz)
	h := int(sz * 2.75)
	if h < 30 {
		return 30
	}
	return float32(h)
}
