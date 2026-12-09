package gamedata

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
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

// QuestInfo describes a localized GBFR quest entry indexed by decimal ID and hex code.
type QuestInfo struct {
	ID   int
	Hex  string
	Name string
}

var (
	questNames map[string]string
	questList  []QuestInfo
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
	questList = make([]QuestInfo, 0, len(questNames))
	for hx, name := range questNames {
		v, err := strconv.ParseInt(hx, 16, 64)
		if err != nil || v <= 0 {
			continue
		}
		questList = append(questList, QuestInfo{
			ID:   int(v),
			Hex:  hx,
			Name: name,
		})
	}
	// Higher quest IDs correspond to higher endgame tiers (ER/PROUD) and should rank first.
	sort.Slice(questList, func(i, j int) bool {
		return questList[i].ID > questList[j].ID
	})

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

// MatchQuests searches embedded quests by Chinese name or hex code.
// Exact name/hex matches come first, followed by higher-tier partial matches.
func MatchQuests(query string, limit int) []QuestInfo {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return nil
	}
	qLower := strings.ToLower(trimmed)
	hexCand := strings.TrimPrefix(strings.TrimPrefix(qLower, "#"), "0x")

	var out []QuestInfo
	seen := make(map[int]struct{})
	add := func(info QuestInfo) bool {
		if _, ok := seen[info.ID]; ok {
			return false
		}
		seen[info.ID] = struct{}{}
		out = append(out, info)
		return limit > 0 && len(out) >= limit
	}

	for _, info := range questList {
		if strings.EqualFold(info.Name, trimmed) || (hexCand != "" && strings.EqualFold(info.Hex, hexCand)) {
			if add(info) {
				return out
			}
		}
	}
	for _, info := range questList {
		nameMatch := strings.Contains(strings.ToLower(info.Name), qLower)
		hexMatch := len(hexCand) >= 3 && strings.HasPrefix(strings.ToLower(info.Hex), hexCand)
		if nameMatch || hexMatch {
			if add(info) {
				return out
			}
		}
	}
	return out
}

func isASCIIHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ParseQuestHexOrID parses an explicit GBFR quest hex code (e.g. "#40B309", "407320", "0x407320"),
// prefixed hex range (e.g. "#40B3" -> 0x40B300..0x40B3FF), or 7-digit decimal quest ID.
func ParseQuestHexOrID(raw string) (questID int, minID int, maxID int, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, 0, 0, false
	}
	lower := strings.ToLower(s)
	hasPrefix := false
	switch {
	case strings.HasPrefix(lower, "#"):
		hasPrefix = true
		s = s[1:]
	case strings.HasPrefix(lower, "0x"):
		hasPrefix = true
		s = s[2:]
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, 0, false
	}

	if len(s) == 6 && isASCIIHex(s) {
		v, err := strconv.ParseInt(s, 16, 64)
		if err == nil && v >= 0x100000 && v <= 0x9FFFFF {
			return int(v), 0, 0, true
		}
	}
	if hasPrefix && len(s) >= 3 && len(s) < 6 && isASCIIHex(s) {
		pad := 6 - len(s)
		minV, err1 := strconv.ParseInt(s+strings.Repeat("0", pad), 16, 64)
		maxV, err2 := strconv.ParseInt(s+strings.Repeat("F", pad), 16, 64)
		if err1 == nil && err2 == nil && minV >= 0x100000 && maxV <= 0x9FFFFF {
			return 0, int(minV), int(maxV), true
		}
	}
	if !hasPrefix && len(s) == 7 && isASCIIDigits(s) {
		v, err := strconv.Atoi(s)
		if err == nil && v >= 1000000 && v <= 9999999 {
			return v, 0, 0, true
		}
	}
	return 0, 0, 0, false
}

// RegionCodeFromLabel maps a UI region filter label to its GBFR numeric region code.
// Returns ok=false for "" or "全部地区"; returns (4, true, true) for "其他" (meaning region > 4).
func RegionCodeFromLabel(label string) (code int, isOther bool, ok bool) {
	switch strings.TrimSpace(label) {
	case "", "全部地区":
		return 0, false, false
	case "全区/不限":
		return 0, false, true
	case "日本":
		return 1, false, true
	case "北美":
		return 2, false, true
	case "亚洲":
		return 3, false, true
	case "欧洲":
		return 4, false, true
	case "其他":
		return 4, true, true
	default:
		return 0, false, false
	}
}
