package uiapp

import (
	"fmt"
	"strconv"
	"strings"

	"gbfr-lobby-browser/internal/gamedata"
	"gbfr-lobby-browser/internal/playfab"
)

// ServerSearchSpec describes how a user's search input maps to a PlayFab OData server query.
type ServerSearchSpec struct {
	RawQuery         string
	Active           bool
	ServerMatch      bool // true when translated into an indexed PlayFab OData Filter
	RequireLocalText bool // also require client-side text match when server range covers multiple quests
	Summary          string

	SessionID  string
	LobbyID    string
	QuestID    int
	QuestIDMin int
	QuestIDMax int
	Purpose    int
	PlayStyle  int
}

// IsExactID reports whether the search targets a single exact Session ID or PlayFab Lobby ID.
func (s ServerSearchSpec) IsExactID() bool {
	return s.SessionID != "" || s.LobbyID != ""
}

// ApplyToQuery writes the server-side search constraints into opts.
func (s ServerSearchSpec) ApplyToQuery(opts *playfab.QueryOptions) {
	if !s.Active || !s.ServerMatch {
		return
	}
	opts.SessionID = s.SessionID
	opts.LobbyID = s.LobbyID
	opts.QuestID = s.QuestID
	opts.QuestIDMin = s.QuestIDMin
	opts.QuestIDMax = s.QuestIDMax
	opts.Purpose = s.Purpose
	opts.PlayStyle = s.PlayStyle
}

// MatchesLobby verifies whether lb satisfies the server search spec locally.
func (s ServerSearchSpec) MatchesLobby(lb playfab.Lobby) bool {
	if !s.Active || !s.ServerMatch {
		return true
	}
	if s.SessionID != "" {
		return strings.EqualFold(lb.SessionID, s.SessionID)
	}
	if s.LobbyID != "" {
		return strings.EqualFold(lb.LobbyID, s.LobbyID)
	}
	if s.QuestID > 0 {
		return lb.QuestID == s.QuestID
	}
	if s.QuestIDMin > 0 || s.QuestIDMax > 0 {
		if lb.QuestID < s.QuestIDMin {
			return false
		}
		if s.QuestIDMax > 0 && lb.QuestID > s.QuestIDMax {
			return false
		}
		if s.RequireLocalText {
			return matchesQuery(lb, strings.ToLower(strings.TrimSpace(s.RawQuery)))
		}
		return true
	}
	if s.Purpose > 0 {
		return lb.Purpose == s.Purpose
	}
	if s.PlayStyle > 0 {
		return lb.PlayStyle == s.PlayStyle
	}
	return true
}

func isASCIIAlnum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
	}
	return true
}

func isLobbyIDChars(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-' || c == '.' || c == '_') {
			return false
		}
	}
	return true
}

func parseDifficultyRange(raw string) (minID, maxID int, summary string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.ReplaceAll(norm, "·", " ")
	norm = strings.ReplaceAll(norm, "-", " ")
	norm = strings.ReplaceAll(norm, "_", " ")
	compact := strings.Join(strings.Fields(norm), " ")
	tight := strings.ReplaceAll(compact, " ", "")

	switch tight {
	case "proud", "p级":
		return 0x407000, 0x407FFF, "难度 PROUD", true
	case "maniac", "m级":
		return 0x406000, 0x406FFF, "难度 MANIAC", true
	case "extreme", "ex":
		return 0x405000, 0x405FFF, "难度 EXTREME", true
	case "veryhard", "vh":
		return 0x404000, 0x404FFF, "难度 VERY HARD", true
	case "hard":
		return 0x403000, 0x403FFF, "难度 HARD", true
	case "normal":
		return 0x402000, 0x402FFF, "难度 NORMAL", true
	case "easy":
		return 0x401000, 0x401FFF, "难度 EASY", true
	case "er", "无尽", "终末拉格纳罗斯":
		return 0x408000, 0x40FFFF, "难度 ER", true
	}

	// Support "r8".."r15" or "er r11" / "err11"
	rest := strings.TrimPrefix(tight, "er")
	if strings.HasPrefix(rest, "r") && len(rest) >= 2 {
		if n, err := strconv.Atoi(rest[1:]); err == nil && n >= 8 && n <= 15 {
			base := 0x400000 + (n << 12)
			return base, base | 0xFFF, fmt.Sprintf("难度 ER · R%d", n), true
		}
	}
	return 0, 0, "", false
}

func parseFreeLobbyMeta(raw string) (purpose int, playStyle int, summary string, ok bool) {
	q := strings.TrimSpace(raw)
	switch q {
	case "攻略任务":
		return 1, 0, "目的 攻略任务", true
	case "刷材料", "刷因子", "刷材料/因子":
		return 2, 0, "目的 刷材料/因子", true
	case "刷熟练度", "刷经验", "刷熟练度/经验":
		return 3, 0, "目的 刷熟练度/经验", true
	case "轻松游玩":
		return 4, 0, "目的 轻松游玩", true
	case "高难挑战":
		return 5, 0, "目的 高难挑战", true
	case "连战":
		return 0, 1, "风格 连战", true
	case "稳扎稳打":
		return 0, 2, "风格 稳扎稳打", true
	case "效率速刷", "速刷":
		return 0, 3, "风格 效率速刷", true
	case "自由交流":
		return 0, 4, "风格 自由交流", true
	default:
		return 0, 0, "", false
	}
}

// ResolveSearchSpec classifies a user query into a PlayFab server-side search spec
// (Session ID, Lobby ID, Quest ID/Hex/Range, Difficulty tier, Free-lobby purpose/style,
// or Chinese quest name) or falls back to local-only filtering (e.g. host nicknames).
func ResolveSearchSpec(raw string) ServerSearchSpec {
	q := strings.TrimSpace(raw)
	if q == "" {
		return ServerSearchSpec{}
	}

	// 1. Exact 16-char GBFR Session ID (string_key2)
	noSpace := strings.ReplaceAll(strings.ReplaceAll(q, " ", ""), "-", "")
	if len(noSpace) == 16 && isASCIIAlnum(noSpace) {
		upper := strings.ToUpper(noSpace)
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     "会话ID " + upper,
			SessionID:   upper,
		}
	}

	// 2. Exact PlayFab LobbyId UUID (string_key1)
	if strings.Contains(q, "-") && (strings.Contains(q, ".r-") || len(q) >= 32) && isLobbyIDChars(q) {
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     "LobbyID",
			LobbyID:     q,
		}
	}

	// 3. Explicit Quest Hex (#40B309 / 407320 / 0x407320), prefixed hex range (#40B3), or 7-digit decimal ID
	if qid, lo, hi, ok := gamedata.ParseQuestHexOrID(q); ok {
		if qid > 0 {
			return ServerSearchSpec{
				RawQuery:    q,
				Active:      true,
				ServerMatch: true,
				Summary:     fmt.Sprintf("%s (#%s)", gamedata.QuestName(qid), gamedata.QuestHex(qid)),
				QuestID:     qid,
			}
		}
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     fmt.Sprintf("任务段 #%X..#%X", lo, hi),
			QuestIDMin:  lo,
			QuestIDMax:  hi,
		}
	}

	// 4. Difficulty tier keyword -> number_key12 range
	if lo, hi, summary, ok := parseDifficultyRange(q); ok {
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     summary,
			QuestIDMin:  lo,
			QuestIDMax:  hi,
		}
	}

	// 5. Free-lobby Purpose / PlayStyle keyword -> number_key3 / number_key4
	if purpose, style, summary, ok := parseFreeLobbyMeta(q); ok {
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     summary,
			Purpose:     purpose,
			PlayStyle:   style,
		}
	}

	// 6. Chinese quest name match via embedded gamedata
	if cands := gamedata.MatchQuests(q, 0); len(cands) > 0 {
		if len(cands) == 1 || strings.EqualFold(cands[0].Name, q) {
			return ServerSearchSpec{
				RawQuery:    q,
				Active:      true,
				ServerMatch: true,
				Summary:     fmt.Sprintf("%s (#%s)", cands[0].Name, cands[0].Hex),
				QuestID:     cands[0].ID,
			}
		}
		minID, maxID := cands[0].ID, cands[0].ID
		for _, c := range cands[1:] {
			if c.ID < minID {
				minID = c.ID
			}
			if c.ID > maxID {
				maxID = c.ID
			}
		}
		if maxID-minID <= 64 {
			return ServerSearchSpec{
				RawQuery:         q,
				Active:           true,
				ServerMatch:      true,
				RequireLocalText: true,
				Summary:          fmt.Sprintf("任务 %q (%d项)", q, len(cands)),
				QuestIDMin:       minID,
				QuestIDMax:       maxID,
			}
		}
		return ServerSearchSpec{
			RawQuery:    q,
			Active:      true,
			ServerMatch: true,
			Summary:     fmt.Sprintf("%s (#%s)", cands[0].Name, cands[0].Hex),
			QuestID:     cands[0].ID,
		}
	}

	// 7. Fallback: host nickname or other JSON-only field (client-side filter only)
	return ServerSearchSpec{
		RawQuery:    q,
		Active:      true,
		ServerMatch: false,
		Summary:     fmt.Sprintf("本地筛选 %q", q),
	}
}
