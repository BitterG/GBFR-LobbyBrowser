package gamedata

import "testing"

func TestSupportCatalogLoaded(t *testing.T) {
	chars := SupportCharacters()
	if len(chars) < 20 {
		t.Fatalf("expected >= 20 characters, got %d", len(chars))
	}
	if got := SupportCharaName("0x2a26b1b2"); got != "古兰" {
		t.Fatalf("expected 古兰 for 0x2a26b1b2, got %q", got)
	}

	traits := SupportTraits()
	if len(traits) < 100 {
		t.Fatalf("expected >= 100 traits, got %d", len(traits))
	}
	if got := SupportTraitName("0xA8A3163B"); got != "刀上舞" {
		t.Fatalf("expected 刀上舞 for 0xA8A3163B, got %q", got)
	}
	if got := SupportSigilName("0x1D409445"); got == "" || got == "0x1D409445" {
		t.Fatalf("expected localized sigil name for 0x1D409445, got %q", got)
	}
	if got := NormalizeHashHex("a8a3163b"); got != "0xA8A3163B" {
		t.Fatalf("expected 0xA8A3163B, got %q", got)
	}
	if got := NormalizeHashHex("0x00000000"); got != "" {
		t.Fatalf("expected empty for zero hash, got %q", got)
	}
	if got := SupportTraitName("0x887AE0B0"); got != "" {
		t.Fatalf("expected empty for sentinel hash, got %q", got)
	}

	skills := SupportSummonSkills()
	if len(skills) < 70 {
		t.Fatalf("expected >= 70 summon skills, got %d", len(skills))
	}
	if got := SupportSummonName("0x0F986ED9"); got == "" || got == "0x0F986ED9" {
		t.Fatalf("expected localized summon name for 0x0F986ED9, got %q", got)
	}
	if got := SupportSummonSkillName("0x9232DC17"); got != "天星之界" {
		t.Fatalf("expected 天星之界 for 0x9232DC17, got %q", got)
	}
	if got := SupportSummonSkillName("0x73220725"); got != "天星之止息" {
		t.Fatalf("expected 天星之止息 for 0x73220725, got %q", got)
	}
	if got := SupportSummonSubName("0x9245DFA4"); got == "" || got == "0x9245DFA4" {
		t.Fatalf("expected localized summon sub param name for 0x9245DFA4, got %q", got)
	}
	if got := SupportMasterLevelFromMSP(0); got != 1 {
		t.Fatalf("expected MLv 1 for MSP 0, got %d", got)
	}
	if got := SupportMasterLevelFromMSP(1639499); got != 50 {
		t.Fatalf("expected MLv 50 for MSP 1639499, got %d", got)
	}
	if got := SupportMasterLevelFromMSP(3309499); got != 55 {
		t.Fatalf("expected MLv 55 for MSP 3309499, got %d", got)
	}
}
