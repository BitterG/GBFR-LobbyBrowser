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
