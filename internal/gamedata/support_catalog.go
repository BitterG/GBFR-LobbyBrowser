package gamedata

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

//go:embed support_catalog.json
var supportCatalogBytes []byte

// SupportCharaInfo describes a playable GBFR character indexed by its runtime/save hash.
type SupportCharaInfo struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
}

// SupportTraitInfo describes a sigil/wrightstone trait (SKILL_*) indexed by hash.
type SupportTraitInfo struct {
	Hash     string `json:"hash"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	NameEN   string `json:"name_en"`
	MaxLevel int    `json:"max_level"`
}

// SupportSummonInfo describes a summon item indexed by hash.
type SupportSummonInfo struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	BaseName string `json:"base_name"`
	Cost     int    `json:"cost"`
	TypeName string `json:"type_name"`
}

// SupportSummonSkillInfo describes a summon main trait indexed by hash.
type SupportSummonSkillInfo struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	MaxLevel int    `json:"max_level"`
}

// SupportSummonSubInfo describes a summon sub parameter indexed by hash.
type SupportSummonSubInfo struct {
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	MaxLevel int    `json:"max_level"`
}

type supportCatalogRaw struct {
	Characters      []SupportCharaInfo       `json:"characters"`
	Traits          []SupportTraitInfo       `json:"traits"`
	SigilNames      map[string]string        `json:"sigil_names"`
	Summons         []SupportSummonInfo      `json:"summons"`
	SummonSkills    []SupportSummonSkillInfo `json:"summon_skills"`
	SummonSubParams []SupportSummonSubInfo   `json:"summon_sub_params"`
}

var (
	supportCharacters        []SupportCharaInfo
	supportCharaNameByHex    map[string]string
	supportTraits            []SupportTraitInfo
	supportTraitByHex        map[string]SupportTraitInfo
	supportSigilNameByHex    map[string]string
	supportSummonByHex       map[string]SupportSummonInfo
	supportSummonSkills      []SupportSummonSkillInfo
	supportSummonSkillByHex  map[string]SupportSummonSkillInfo
	supportSummonSubByHex    map[string]SupportSummonSubInfo
)

// MaxMasteryLevel is the maximum character mastery level in GBFR 2.0.2 (chara_master_exp.tbl).
const MaxMasteryLevel = 55

// characterMasterExpThresholds mirrors chara_master_exp.tbl 2.0.2.
// Index 1 is MLv 1 (MSP 0); indices 51..55 are post-50 progression stars.
var characterMasterExpThresholds = [MaxMasteryLevel + 1]uint32{
	0, 0, 3000, 6000, 9000, 12000, 15000, 20000, 25000, 30000,
	37500, 45000, 52500, 60000, 67500, 77500, 87500, 97500, 109500, 121500,
	136500, 151500, 166500, 181500, 198500, 215500, 232500, 249500, 269500, 289500,
	339500, 389500, 439500, 489500, 539500, 589500, 639500, 689500, 739500, 789500,
	864500, 939500, 1014500, 1089500, 1164500, 1239500, 1314500, 1389500, 1464500, 1539500,
	1639499, 1839499, 2089499, 2409499, 2809499, 3309499,
}

// RiskySupportTraits lists common negative or AI-unfriendly trait hashes for one-click exclusion presets.
var RiskySupportTraits = []string{
	"0xA8A3163B", // 刀上舞 (Glass Cannon)
	"0x70395731", // 穷寇心 (Berserker)
	"0x333E5862", // 骰子剑 (Roll of the Die)
	"0xEC1C6779", // 摇曳步 (Flight over Fight)
	"0x82CE278D", // 身无长技 (Less Is More)
	"0x71F11A9B", // 暴君 (Tyranny)
	"0x8F502F0D", // 奋不顾身 (Life on the Line)
	"0xDC225C96", // 修罗 (Power Hungry)
}

// RiskySummonTraits lists common negative or high-risk summon main trait hashes for one-click exclusion presets.
var RiskySummonTraits = []string{
	"0xA8A3163B", // 刀上舞
	"0x70395731", // 穷寇心
	"0x71F11A9B", // 暴君 (最大HP降低)
	"0x9232DC17", // 天星之界 (最大HP-30%)
	"0x73220725", // 天星之止息 (来自同伴的HP回复无效)
	"0x82CE278D", // 身无长技
	"0x8F502F0D", // 奋不顾身
	"0xDC225C96", // 修罗
	"0x6018372B", // 挑衅
}

func init() {
	var raw supportCatalogRaw
	_ = json.Unmarshal(supportCatalogBytes, &raw)

	supportCharacters = make([]SupportCharaInfo, 0, len(raw.Characters))
	supportCharaNameByHex = make(map[string]string, len(raw.Characters))
	for _, c := range raw.Characters {
		hx := NormalizeHashHex(c.Hash)
		if hx == "" || c.Name == "" {
			continue
		}
		info := SupportCharaInfo{Hash: hx, Name: c.Name}
		supportCharacters = append(supportCharacters, info)
		supportCharaNameByHex[hx] = c.Name
	}

	supportTraits = make([]SupportTraitInfo, 0, len(raw.Traits))
	supportTraitByHex = make(map[string]SupportTraitInfo, len(raw.Traits))
	for _, t := range raw.Traits {
		hx := NormalizeHashHex(t.Hash)
		if hx == "" {
			continue
		}
		info := SupportTraitInfo{
			Hash:     hx,
			ID:       t.ID,
			Name:     t.Name,
			NameEN:   t.NameEN,
			MaxLevel: t.MaxLevel,
		}
		supportTraits = append(supportTraits, info)
		supportTraitByHex[hx] = info
	}

	supportSigilNameByHex = make(map[string]string, len(raw.SigilNames))
	for k, v := range raw.SigilNames {
		hx := NormalizeHashHex(k)
		if hx != "" && v != "" {
			supportSigilNameByHex[hx] = v
		}
	}

	supportSummonByHex = make(map[string]SupportSummonInfo, len(raw.Summons))
	for _, s := range raw.Summons {
		hx := NormalizeHashHex(s.Hash)
		if hx == "" {
			continue
		}
		info := SupportSummonInfo{
			Hash:     hx,
			Name:     s.Name,
			BaseName: s.BaseName,
			Cost:     s.Cost,
			TypeName: s.TypeName,
		}
		supportSummonByHex[hx] = info
	}

	supportSummonSkills = make([]SupportSummonSkillInfo, 0, len(raw.SummonSkills))
	supportSummonSkillByHex = make(map[string]SupportSummonSkillInfo, len(raw.SummonSkills))
	for _, sk := range raw.SummonSkills {
		hx := NormalizeHashHex(sk.Hash)
		if hx == "" {
			continue
		}
		info := SupportSummonSkillInfo{
			Hash:     hx,
			Name:     sk.Name,
			MaxLevel: sk.MaxLevel,
		}
		supportSummonSkills = append(supportSummonSkills, info)
		supportSummonSkillByHex[hx] = info
	}

	supportSummonSubByHex = make(map[string]SupportSummonSubInfo, len(raw.SummonSubParams))
	for _, sb := range raw.SummonSubParams {
		hx := NormalizeHashHex(sb.Hash)
		if hx == "" {
			continue
		}
		supportSummonSubByHex[hx] = SupportSummonSubInfo{
			Hash:     hx,
			Name:     sb.Name,
			MaxLevel: sb.MaxLevel,
		}
	}
}

// NormalizeHashHex formats a hex hash string (with or without 0x) as uppercase "0xXXXXXXXX".
// Returns "" for empty, invalid, or zero/sentinel inputs.
func NormalizeHashHex(s string) string {
	t := strings.TrimSpace(s)
	if t == "" {
		return ""
	}
	if strings.HasPrefix(t, "0x") || strings.HasPrefix(t, "0X") {
		t = t[2:]
	}
	v, err := strconv.ParseUint(t, 16, 32)
	if err != nil || v == 0 {
		return ""
	}
	return fmt.Sprintf("0x%08X", uint32(v))
}

// SupportCharacters returns a copy of all known playable character entries.
func SupportCharacters() []SupportCharaInfo {
	out := make([]SupportCharaInfo, len(supportCharacters))
	copy(out, supportCharacters)
	return out
}

// SupportTraits returns a copy of all known sigil/wrightstone trait entries.
func SupportTraits() []SupportTraitInfo {
	out := make([]SupportTraitInfo, len(supportTraits))
	copy(out, supportTraits)
	return out
}

// SupportCharaName resolves a character hash hex string to its Simplified Chinese name.
func SupportCharaName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" {
		return "未知角色"
	}
	if name, ok := supportCharaNameByHex[hx]; ok {
		return name
	}
	return hx
}

// SupportTraitName resolves a trait hash hex string to its Chinese name (falling back to English or hex).
func SupportTraitName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" || hx == "0x887AE0B0" {
		return ""
	}
	if info, ok := supportTraitByHex[hx]; ok {
		if info.Name != "" {
			return info.Name
		}
		if info.NameEN != "" {
			return info.NameEN
		}
	}
	return hx
}

// SupportSigilName resolves a sigil item hash hex string to its Chinese name.
func SupportSigilName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" || hx == "0x887AE0B0" {
		return ""
	}
	if name, ok := supportSigilNameByHex[hx]; ok {
		return name
	}
	return hx
}

// SupportSummonSkills returns a copy of all known summon main trait entries.
func SupportSummonSkills() []SupportSummonSkillInfo {
	out := make([]SupportSummonSkillInfo, len(supportSummonSkills))
	copy(out, supportSummonSkills)
	return out
}

// SupportSummonName resolves a summon hash hex string to its short Chinese name.
func SupportSummonName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" || hx == "0x887AE0B0" {
		return ""
	}
	if info, ok := supportSummonByHex[hx]; ok {
		if info.BaseName != "" {
			return info.BaseName
		}
		if info.Name != "" {
			return info.Name
		}
	}
	return hx
}

// SupportSummonSkillName resolves a summon main trait hash hex string to its Chinese name.
func SupportSummonSkillName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" || hx == "0x887AE0B0" {
		return ""
	}
	if info, ok := supportSummonSkillByHex[hx]; ok && info.Name != "" {
		return info.Name
	}
	if name := SupportTraitName(hx); name != "" && name != hx {
		return name
	}
	return hx
}

// SupportSummonSubName resolves a summon sub parameter hash hex string to its Chinese name.
func SupportSummonSubName(hashHex string) string {
	hx := NormalizeHashHex(hashHex)
	if hx == "" || hx == "0x887AE0B0" {
		return ""
	}
	if info, ok := supportSummonSubByHex[hx]; ok && info.Name != "" {
		return info.Name
	}
	return hx
}

// SupportMasterLevelFromMSP converts total master_exp (MSP) into character mastery level (1..55).
func SupportMasterLevelFromMSP(msp uint32) int {
	lv := 1
	for i := 2; i <= MaxMasteryLevel; i++ {
		if msp >= characterMasterExpThresholds[i] {
			lv = i
		} else {
			break
		}
	}
	return lv
}
