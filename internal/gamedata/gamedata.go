package gamedata

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed quests_zh.json
var questsZHBytes []byte

//go:embed characters_zh.json
var charsZHBytes []byte

type questEntry struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

var (
	questNames map[string]string
	charNames  map[string]string
)

func init() {
	rawQ := make(map[string]questEntry)
	_ = json.Unmarshal(questsZHBytes, &rawQ)
	questNames = make(map[string]string, len(rawQ))
	for k, v := range rawQ {
		if v.Text != "" {
			questNames[strings.ToUpper(strings.TrimSpace(k))] = v.Text
		}
	}

	rawC := make(map[string]string)
	_ = json.Unmarshal(charsZHBytes, &rawC)
	charNames = make(map[string]string, len(rawC))
	for k, v := range rawC {
		if v != "" {
			charNames[strings.ToUpper(strings.TrimSpace(k))] = v
		}
	}
}

// QuestHex formats a decimal quest ID (from PlayFab number_key12) as uppercase hex (e.g. "407320").
func QuestHex(questID int) string {
	if questID <= 0 {
		return ""
	}
	return fmt.Sprintf("%X", questID)
}

// QuestName resolves a decimal quest ID to its Simplified Chinese quest name.
// Unknown IDs (such as newer Endless Ragnarok 2.0.x quests) fall back to "任务 #<HEX>".
func QuestName(questID int) string {
	if questID <= 0 {
		return "未指定任务"
	}
	hx := QuestHex(questID)
	if name, ok := questNames[hx]; ok && name != "" {
		return name
	}
	return "任务 #" + hx
}

// DifficultyFromQuestID returns the GBFR difficulty tier label from questRank or questID.
func DifficultyFromQuestID(questID int, questRank int) string {
	rank := questRank
	if rank <= 0 && questID > 0 {
		// Standard GBFR quest IDs encode the difficulty tier in the 3rd hex digit of 0x40<R>xxx.
		hx := QuestHex(questID)
		if len(hx) == 6 && strings.HasPrefix(hx, "40") {
			c := hx[2]
			switch {
			case c >= '1' && c <= '9':
				rank = int(c - '0')
			case c >= 'A' && c <= 'F':
				rank = int(c-'A') + 10
			}
		}
	}
	switch rank {
	case 0:
		return "不限"
	case 1:
		return "EASY"
	case 2:
		return "NORMAL"
	case 3:
		return "HARD"
	case 4:
		return "VERY HARD"
	case 5:
		return "EXTREME"
	case 6:
		return "MANIAC"
	case 7:
		return "PROUD"
	default:
		return fmt.Sprintf("ER · R%d", rank)
	}
}

// PlatformName maps GBFR leader_platform enum values to display labels.
func PlatformName(p int) string {
	switch p {
	case 0:
		return "Windows"
	case 1:
		return "Steam"
	case 2:
		return "PS4"
	case 3:
		return "PS5"
	case 4:
		return "Xbox"
	case 5:
		return "Switch 2"
	default:
		if p < 0 {
			return "未知"
		}
		return fmt.Sprintf("平台%d", p)
	}
}

// RegionName maps GBFR matching region enum values to Chinese labels.
func RegionName(r int) string {
	switch r {
	case 0:
		return "全区/不限"
	case 1:
		return "日本"
	case 2:
		return "北美"
	case 3:
		return "亚洲"
	case 4:
		return "欧洲"
	case 5:
		return "南美"
	case 6:
		return "大洋洲"
	case 7:
		return "其他"
	default:
		return fmt.Sprintf("区%d", r)
	}
}

// PurposeName maps free-session purpose enum values to Chinese labels.
func PurposeName(p int) string {
	switch p {
	case 0, -1:
		return "不限目的"
	case 1:
		return "攻略任务"
	case 2:
		return "刷材料/因子"
	case 3:
		return "刷熟练度/经验"
	case 4:
		return "轻松游玩"
	case 5:
		return "高难挑战"
	default:
		return fmt.Sprintf("目的#%d", p)
	}
}

// PlayStyleName maps free-session play_style enum values to Chinese labels.
func PlayStyleName(s int) string {
	switch s {
	case 0, -1:
		return "不限风格"
	case 1:
		return "连战"
	case 2:
		return "稳扎稳打"
	case 3:
		return "效率速刷"
	case 4:
		return "自由交流"
	default:
		return fmt.Sprintf("风格#%d", s)
	}
}

// LookupCharacter returns a Chinese character name by model code (e.g. "PL0000") if known.
func LookupCharacter(code string) string {
	return charNames[strings.ToUpper(strings.TrimSpace(code))]
}
