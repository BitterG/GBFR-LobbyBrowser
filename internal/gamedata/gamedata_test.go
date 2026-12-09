package gamedata

import (
	"strings"
	"testing"
)

func TestQuestAndEnums(t *testing.T) {
	// 4223776 == 0x407320 (The Final Vision / 终末的幻象 or Zero/etc in zh-CN)
	if hx := QuestHex(4223776); hx != "407320" {
		t.Fatalf("QuestHex(4223776) = %q, want 407320", hx)
	}
	name := QuestName(4223776)
	if name == "" || strings.HasPrefix(name, "任务 #") {
		t.Fatalf("expected localized quest name for 407320, got %q", name)
	}
	if got := QuestName(4240148); got == "" {
		t.Fatalf("expected non-empty fallback for 4240148")
	}

	if d := DifficultyFromQuestID(4223776, 0); d != "PROUD" {
		t.Fatalf("DifficultyFromQuestID(407320) = %q, want PROUD", d)
	}
	if d := DifficultyFromQuestID(4240148, 11); d != "ER · R11" {
		t.Fatalf("DifficultyFromQuestID(40B314, 11) = %q, want ER · R11", d)
	}
	for p, want := range map[int]string{
		-1: "未知",
		0:  "Windows",
		1:  "Steam",
		2:  "PS4",
		3:  "PS5",
		4:  "Xbox",
		5:  "Switch 2",
		9:  "平台9",
	} {
		if got := PlatformName(p); got != want {
			t.Fatalf("PlatformName(%d) = %q, want %q", p, got, want)
		}
	}
	if RegionName(1) != "日本" || RegionName(0) != "全区/不限" {
		t.Fatalf("unexpected region mapping")
	}
}

func TestMatchQuestsParseHexAndRegion(t *testing.T) {
	// Exact quest name
	cands := MatchQuests("终焉幻影", 5)
	if len(cands) == 0 || cands[0].ID != 0x407320 || cands[0].Hex != "407320" {
		t.Fatalf("MatchQuests(终焉幻影) = %+v", cands)
	}
	// Exact name should rank before partial matches ("红莲" before "红莲暴怒，地绝涌动")
	red := MatchQuests("红莲", 5)
	if len(red) < 2 || red[0].Hex != "407301" || red[1].Hex != "407310" {
		t.Fatalf("MatchQuests(红莲) = %+v", red)
	}
	// Hex lookup
	byHex := MatchQuests("#407321", 5)
	if len(byHex) != 1 || byHex[0].Name != "Zero" {
		t.Fatalf("MatchQuests(#407321) = %+v", byHex)
	}

	// ParseQuestHexOrID: exact 6-hex, prefixed unknown ER hex, hex prefix range, 7-digit decimal
	if id, lo, hi, ok := ParseQuestHexOrID("#40B309"); !ok || id != 0x40B309 || lo != 0 || hi != 0 {
		t.Fatalf("ParseQuestHexOrID(#40B309) = (%d,%d,%d,%v)", id, lo, hi, ok)
	}
	if id, _, _, ok := ParseQuestHexOrID("407320"); !ok || id != 4223776 {
		t.Fatalf("ParseQuestHexOrID(407320) = (%d,%v)", id, ok)
	}
	if id, _, _, ok := ParseQuestHexOrID("0x40b301"); !ok || id != 0x40B301 {
		t.Fatalf("ParseQuestHexOrID(0x40b301) = (%d,%v)", id, ok)
	}
	if id, lo, hi, ok := ParseQuestHexOrID("#40B3"); !ok || id != 0 || lo != 0x40B300 || hi != 0x40B3FF {
		t.Fatalf("ParseQuestHexOrID(#40B3) = (%d,%X,%X,%v)", id, lo, hi, ok)
	}
	if id, _, _, ok := ParseQuestHexOrID("4240137"); !ok || id != 4240137 {
		t.Fatalf("ParseQuestHexOrID(4240137) = (%d,%v)", id, ok)
	}
	if _, _, _, ok := ParseQuestHexOrID("18R6SGXLALF0W02C"); ok {
		t.Fatalf("16-char session ID must not parse as quest ID")
	}
	if _, _, _, ok := ParseQuestHexOrID("40B3"); ok {
		t.Fatalf("unprefixed 4-char hex must not parse as quest range")
	}

	// RegionCodeFromLabel
	if _, _, ok := RegionCodeFromLabel("全部地区"); ok {
		t.Fatalf("全部地区 should not produce a region filter")
	}
	if code, isOther, ok := RegionCodeFromLabel("全区/不限"); !ok || isOther || code != 0 {
		t.Fatalf("RegionCodeFromLabel(全区/不限) = (%d,%v,%v)", code, isOther, ok)
	}
	if code, isOther, ok := RegionCodeFromLabel("亚洲"); !ok || isOther || code != 3 {
		t.Fatalf("RegionCodeFromLabel(亚洲) = (%d,%v,%v)", code, isOther, ok)
	}
	if code, isOther, ok := RegionCodeFromLabel("其他"); !ok || !isOther || code != 4 {
		t.Fatalf("RegionCodeFromLabel(其他) = (%d,%v,%v)", code, isOther, ok)
	}
}
