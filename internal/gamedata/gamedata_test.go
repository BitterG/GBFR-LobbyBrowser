package gamedata

import (
	"strings"
	"testing"
)

func TestQuestAndEnums(t *testing.T) {
	// 4223776 == 0x407320 (The Final Vision / 终焉幻影)
	if hx := QuestHex(4223776); hx != "407320" {
		t.Fatalf("QuestHex(4223776) = %q, want 407320", hx)
	}

	questCases := []struct {
		id       int
		wantHex  string
		wantName string
		wantDiff string
	}{
		{4223776, "407320", "终焉幻影", "PROUD"},
		{4227841, "408301", "极星双辉", "CHAOS"},
		{4231959, "409317", "蕴藏的可能性<生机>", "CHAOS+"},
		{4236041, "40A309", "紫银黄昏", "CHAOS++"},
		{4240129, "40B301", "世界临界", "INFINITY"},
		{4240148, "40B314", "混沌临界", "INFINITY"},
		{4240150, "40B316", "至理临界", "INFINITY"},
	}
	for _, tc := range questCases {
		if hx := QuestHex(tc.id); hx != tc.wantHex {
			t.Fatalf("QuestHex(%d) = %q, want %q", tc.id, hx, tc.wantHex)
		}
		if got := QuestName(tc.id); got != tc.wantName {
			t.Fatalf("QuestName(%d / 0x%s) = %q, want %q", tc.id, tc.wantHex, got, tc.wantName)
		}
		if d := DifficultyFromQuestID(tc.id, 0); d != tc.wantDiff {
			t.Fatalf("DifficultyFromQuestID(%d / 0x%s, 0) = %q, want %q", tc.id, tc.wantHex, d, tc.wantDiff)
		}
	}

	// Dummy placeholder entries ("亚亚亚...") and unknown IDs must fall back cleanly.
	for _, tc := range []struct {
		id   int
		want string
	}{
		{5234689, "任务 #4FE001"},
		{5242879, "任务 #4FFFFF"},
	} {
		got := QuestName(tc.id)
		if got != tc.want || strings.Contains(got, "亚") {
			t.Fatalf("QuestName(%d) = %q, want %q", tc.id, got, tc.want)
		}
	}

	for _, tc := range []struct {
		id   int
		want string
	}{
		{0x401301, "EASY"},
		{0x402301, "NORMAL"},
		{0x403301, "HARD"},
		{0x404309, "VERY HARD"},
		{0x405303, "EXTREME"},
		{0x406101, "MANIAC"},
	} {
		if d := DifficultyFromQuestID(tc.id, 0); d != tc.want {
			t.Fatalf("DifficultyFromQuestID(0x%X, 0) = %q, want %q", tc.id, d, tc.want)
		}
	}

	if d := DifficultyFromQuestID(4240148, 11); d != "INFINITY" {
		t.Fatalf("DifficultyFromQuestID(40B314, 11) = %q, want INFINITY", d)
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

	// ParseDifficultyQuery & DifficultyRankFromFilter
	diffCases := []struct {
		in        string
		wantRank  int
		wantMin   int
		wantMax   int
		wantLabel string
	}{
		{"EASY", 1, 0x401000, 0x401FFF, "EASY"},
		{"NORMAL", 2, 0x402000, 0x402FFF, "NORMAL"},
		{"HARD", 3, 0x403000, 0x403FFF, "HARD"},
		{"VERY HARD", 4, 0x404000, 0x404FFF, "VERY HARD"},
		{"VH", 4, 0x404000, 0x404FFF, "VERY HARD"},
		{"EXTREME", 5, 0x405000, 0x405FFF, "EXTREME"},
		{"ex", 5, 0x405000, 0x405FFF, "EXTREME"},
		{"MANIAC", 6, 0x406000, 0x406FFF, "MANIAC"},
		{"PROUD", 7, 0x407000, 0x407FFF, "PROUD"},
		{"CHAOS", 8, 0x408000, 0x408FFF, "CHAOS"},
		{"C", 8, 0x408000, 0x408FFF, "CHAOS"},
		{"CHAOS+", 9, 0x409000, 0x409FFF, "CHAOS+"},
		{"c+", 9, 0x409000, 0x409FFF, "CHAOS+"},
		{"CHAOS++", 10, 0x40A000, 0x40AFFF, "CHAOS++"},
		{"C++", 10, 0x40A000, 0x40AFFF, "CHAOS++"},
		{"CHAOS＋＋", 10, 0x40A000, 0x40AFFF, "CHAOS++"},
		{"R10", 10, 0x40A000, 0x40AFFF, "CHAOS++"},
		{"INFINITY", 11, 0x40B000, 0x40BFFF, "INFINITY"},
		{"inf", 11, 0x40B000, 0x40BFFF, "INFINITY"},
		{"ER · R11", 11, 0x40B000, 0x40BFFF, "INFINITY"},
		{"ER", 0, 0x408000, 0x40FFFF, "CHAOS~INFINITY"},
	}
	for _, tc := range diffCases {
		r, lo, hi, lbl, ok := ParseDifficultyQuery(tc.in)
		if !ok || r != tc.wantRank || lo != tc.wantMin || hi != tc.wantMax || lbl != tc.wantLabel {
			t.Fatalf("ParseDifficultyQuery(%q) = (%d,0x%X,0x%X,%q,%v), want (%d,0x%X,0x%X,%q,true)",
				tc.in, r, lo, hi, lbl, ok, tc.wantRank, tc.wantMin, tc.wantMax, tc.wantLabel)
		}
	}
	if _, _, _, ok := DifficultyRankFromFilter("全部难度"); ok {
		t.Fatalf("全部难度 should not produce a difficulty filter")
	}
	if r, lo, hi, ok := DifficultyRankFromFilter("CHAOS++"); !ok || r != 10 || lo != 0x40A000 || hi != 0x40AFFF {
		t.Fatalf("DifficultyRankFromFilter(CHAOS++) = (%d,0x%X,0x%X,%v)", r, lo, hi, ok)
	}
}
