package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dotabuff/manta/dota"
	"google.golang.org/protobuf/proto"
)

func TestKeepCombatEntry(t *testing.T) {
	for n, name := range dota.DOTA_COMBATLOG_TYPES_name {
		typ := dota.DOTA_COMBATLOG_TYPES(n)
		m := &dota.CMsgDOTACombatLogEntry{Type: &typ}
		want := map[string]bool{"DOTA_COMBATLOG_BUYBACK": true, "DOTA_COMBATLOG_PURCHASE": true, "DOTA_COMBATLOG_GOLD": true, "DOTA_COMBATLOG_XP": true, "DOTA_COMBATLOG_PLAYERSTATS": true, "DOTA_COMBATLOG_TEAM_BUILDING_KILL": true, "DOTA_COMBATLOG_FIRST_BLOOD": true}[name]
		if keepCombatEntry(m, nil) != want {
			t.Errorf("filter %s", name)
		}
		m.IsAttackerHero = proto.Bool(true)
		if !keepCombatEntry(m, nil) {
			t.Errorf("attacker hero %s", name)
		}
		m.IsAttackerHero = nil
		m.IsTargetHero = proto.Bool(true)
		if !keepCombatEntry(m, nil) {
			t.Errorf("target hero %s", name)
		}
	}
}

func TestKeepCombatEntryNonHeroObjectiveDeaths(t *testing.T) {
	names := map[uint32]string{
		1: "npc_dota_roshan",
		2: "npc_dota_miniboss",
		3: "npc_dota_courier",
		4: "npc_dota_creep_goodguys_melee",
		5: "npc_dota_neutral_kobold",
	}
	lookup := func(i uint32) string { return names[i] }
	death := dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH
	damage := dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DAMAGE

	for _, id := range []uint32{1, 2, 3} {
		m := &dota.CMsgDOTACombatLogEntry{Type: &death, TargetName: proto.Uint32(id)}
		if !keepCombatEntry(m, lookup) {
			t.Fatalf("expected non-hero death of %s to be kept", names[id])
		}
		// Non-hero damage to Roshan/Tormentor/courier must not be kept by the death allowlist.
		dm := &dota.CMsgDOTACombatLogEntry{Type: &damage, TargetName: proto.Uint32(id)}
		if keepCombatEntry(dm, lookup) {
			t.Fatalf("expected non-hero damage to %s not to be kept", names[id])
		}
	}
	for _, id := range []uint32{4, 5} {
		m := &dota.CMsgDOTACombatLogEntry{Type: &death, TargetName: proto.Uint32(id)}
		if keepCombatEntry(m, lookup) {
			t.Fatalf("expected non-hero death of %s to be dropped", names[id])
		}
	}
	// Missing TargetName must not match even if lookup(0) were special.
	mNoTarget := &dota.CMsgDOTACombatLogEntry{Type: &death}
	if keepCombatEntry(mNoTarget, func(uint32) string { return "npc_dota_roshan" }) {
		t.Fatal("death with nil TargetName must not match")
	}
}

func TestTacticalVersionAndTalentFiltering(t *testing.T) {
	if tacticalVersion != 5 {
		t.Fatalf("tacticalVersion = %d, want 5", tacticalVersion)
	}
	if !shouldSkipHandle("generic_hidden", int32(1)) {
		t.Fatal("generic_hidden must always be skipped")
	}
	if !shouldSkipHandle("special_bonus_unique_axe_2", nil) {
		t.Fatal("talent with nil level must be skipped")
	}
	if !shouldSkipHandle("special_bonus_unique_axe_2", int32(0)) {
		t.Fatal("unlearned talent (level 0) must be skipped")
	}
	if shouldSkipHandle("special_bonus_unique_axe_2", int32(1)) {
		t.Fatal("learned talent (level > 0) must be kept")
	}
	if shouldSkipHandle("axe_berserkers_call", int32(0)) {
		t.Fatal("regular unlearned ability must be kept")
	}
	if shouldSkipHandle("axe_berserkers_call", int32(4)) {
		t.Fatal("regular learned ability must be kept")
	}
}

func TestHeroV5SlotMappingAndEconomyFields(t *testing.T) {
	// Default Radiant 0..4 and Dire 5..9 slot mapping without m_iTeamSlot
	for p := 0; p < 5; p++ {
		slot, ok := resolveTeamSlot(nil, p, 2)
		if !ok || slot != p {
			t.Fatalf("radiant player %d -> (%d, %v)", p, slot, ok)
		}
	}
	for p := 5; p < 10; p++ {
		slot, ok := resolveTeamSlot(nil, p, 3)
		if !ok || slot != p-5 {
			t.Fatalf("dire player %d -> (%d, %v)", p, slot, ok)
		}
	}
	// Explicit m_vecPlayerTeamData.%04d.m_iTeamSlot overrides default index
	resMap := map[string]interface{}{
		"m_vecPlayerTeamData.0007.m_iTeamSlot":            int32(3),
		"m_vecPlayerTeamData.0007.m_iSelectedHeroVariant": int32(2),
	}
	resGet := func(k string) interface{} { return resMap[k] }
	if slot, ok := resolveTeamSlot(resGet, 7, 3); !ok || slot != 3 {
		t.Fatalf("explicit team slot failed: (%d, %v)", slot, ok)
	}
	// Unknown player / non-playing team stays unknown
	if _, ok := resolveTeamSlot(nil, 12, 2); ok {
		t.Fatal("out-of-range player must not resolve a slot")
	}
	if _, ok := resolveTeamSlot(nil, 0, 1); ok {
		t.Fatal("spectator team must not resolve a slot")
	}

	// Hero XP prefers m_iCurrentXP; gold & buyback_cd come from CDOTA_Data* slot 3
	heroMap := map[string]interface{}{"m_iCurrentXP": int32(12450)}
	dataMap := map[string]interface{}{
		"m_vecDataTeam.0003.m_iTotalEarnedXP":        int32(12400),
		"m_vecDataTeam.0003.m_iReliableGold":         int32(1100),
		"m_vecDataTeam.0003.m_iUnreliableGold":       int32(450),
		"m_vecDataTeam.0003.m_flBuybackCooldownTime": float32(2572.5),
	}
	xp, rel, unrel, bb, facet := heroV5Fields(
		func(k string) interface{} { return heroMap[k] },
		resGet,
		func(k string) interface{} { return dataMap[k] },
		7, 3, 2100.0, true,
	)
	if xp != int64(12450) || rel != int64(1100) || unrel != int64(450) || bb != float64(472.5) || facet != int64(2) {
		t.Fatalf("got xp=%v rel=%v unrel=%v bb=%v facet=%v", xp, rel, unrel, bb, facet)
	}

	// Fallback to m_iTotalEarnedXP when m_iCurrentXP is absent; expired buyback clamps to 0;
	// fallback facet to m_nSelectedHeroFacet (uint64) without signed overflow.
	highFacet := uint64(1)<<63 | 42
	resFacetMap := map[string]interface{}{
		"m_vecPlayerTeamData.0005.m_nSelectedHeroFacet": highFacet,
	}
	dataMap2 := map[string]interface{}{
		"m_vecDataTeam.0000.m_iTotalEarnedXP":        int32(800),
		"m_vecDataTeam.0000.m_flBuybackCooldownTime": float32(100.0),
	}
	xp2, rel2, unrel2, bb2, facet2 := heroV5Fields(
		func(string) interface{} { return nil },
		func(k string) interface{} { return resFacetMap[k] },
		func(k string) interface{} { return dataMap2[k] },
		5, 3, 500.0, true,
	)
	if xp2 != int64(800) || rel2 != nil || unrel2 != nil || bb2 != float64(0) || facet2 != highFacet {
		t.Fatalf("fallback got xp=%v rel=%v unrel=%v bb=%v facet=%v", xp2, rel2, unrel2, bb2, facet2)
	}

	// Unknown stays nil (never 0) when both hero and data sources lack values.
	xpNil, relNil, unrelNil, bbNil, facetNil := heroV5Fields(
		func(string) interface{} { return nil },
		nil,
		nil,
		0, 2, 500.0, true,
	)
	if xpNil != nil || relNil != nil || unrelNil != nil || bbNil != nil || facetNil != nil {
		t.Fatalf("missing fields became non-nil: %v %v %v %v %v", xpNil, relNil, unrelNil, bbNil, facetNil)
	}
}

func TestGlyphCooldownEdgeDetection(t *testing.T) {
	// Test both explicit m_flGlyphCooldownRadiant/Dire and live Source 2 m_fGoodGlyphCooldown/m_fBadGlyphCooldown.
	for _, tc := range []struct {
		name    string
		radKey  string
		direKey string
	}{
		{"explicit_radiant_dire", "m_pGameRules.m_flGlyphCooldownRadiant", "m_pGameRules.m_flGlyphCooldownDire"},
		{"source2_good_bad", "m_pGameRules.m_fGoodGlyphCooldown", "m_pGameRules.m_fBadGlyphCooldown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &glyphTracker{}
			mk := func(rad, dire float32) func(string) interface{} {
				return func(k string) interface{} {
					if k == tc.radKey {
						return rad
					}
					if k == tc.direKey {
						return dire
					}
					return nil
				}
			}
			// Initial baseline (0, 0) emits nothing
			if ev := g.observe(mk(0, 0), 0, true, 100); len(ev) != 0 {
				t.Fatalf("initial baseline emitted: %v", ev)
			}
			// Radiant uses glyph (0 -> 800)
			ev := g.observe(mk(800, 0), 500.0, true, 15000)
			if len(ev) != 1 || ev[0]["type"] != "DOTA_GLYPH" || ev[0]["team"] != 2 || ev[0]["t"] != 500.0 || ev[0]["tick"] != uint32(15000) {
				t.Fatalf("expected radiant glyph event, got %v", ev)
			}
			// Same value or minor float jitter does not re-emit
			if ev := g.observe(mk(800.5, 0), 501.0, true, 15030); len(ev) != 0 {
				t.Fatalf("jitter should not re-emit: %v", ev)
			}
			// T1 tower refresh lowers cooldown (800.5 -> 0): must NOT emit
			if ev := g.observe(mk(0, 0), 600.0, true, 18000); len(ev) != 0 {
				t.Fatalf("refresh drop should not emit: %v", ev)
			}
			// Both Radiant (0 -> 910) and Dire (0 -> 910) trigger
			ev2 := g.observe(mk(910, 910), 610.0, true, 18300)
			if len(ev2) != 2 || ev2[0]["team"] != 2 || ev2[1]["team"] != 3 {
				t.Fatalf("expected both teams to emit glyph, got %v", ev2)
			}
			// Unknown clock must not emit bogus timestamp
			if ev := g.observe(mk(1200, 910), 0, false, 20000); len(ev) != 0 {
				t.Fatalf("unknown clock must not emit: %v", ev)
			}
		})
	}
}

func TestWardDeletionHPAndRadarEvents(t *testing.T) {
	base := Row{"entity_id": "42:7", "team": int64(2), "x": 100.0, "y": -200.0, "kind": "observer", "event": "created", "t": 120.0}

	// Dewarded ward: hp == 0
	dewarded := wardDeletedRow(base, 250.0, func(k string) interface{} {
		switch k {
		case "m_iHealth":
			return int32(0)
		case "m_iMaxHealth":
			return int32(200)
		}
		return nil
	})
	if dewarded["event"] != "deleted" || dewarded["t"] != 250.0 || dewarded["hp"] != int64(0) || dewarded["max_hp"] != int64(200) {
		t.Fatalf("unexpected dewarded row: %v", dewarded)
	}

	// Expired ward: hp > 0
	expired := wardDeletedRow(base, 480.0, func(k string) interface{} {
		switch k {
		case "m_iHealth":
			return int32(200)
		case "m_iMaxHealth":
			return int32(200)
		}
		return nil
	})
	if expired["hp"] != int64(200) || expired["max_hp"] != int64(200) {
		t.Fatalf("unexpected expired ward row: %v", expired)
	}

	// Missing HP stays nil (unknown is not 0)
	unknown := wardDeletedRow(base, 480.0, func(string) interface{} { return nil })
	if unknown["hp"] != nil || unknown["max_hp"] != nil {
		t.Fatalf("missing ward hp must stay nil: %v", unknown)
	}

	// RadarAlert row resolves team and keeps x/y nil honestly
	alert := radarAlertRow(&dota.CDOTAUserMsg_RadarAlert{PlayerId: proto.Int32(6), Negative: proto.Bool(false)}, 720.0, 21600, nil)
	if alert["type"] != "DOTA_RADAR_ALERT" || alert["team"] != int64(3) || alert["player_id"] != int32(6) || alert["x"] != nil || alert["y"] != nil {
		t.Fatalf("unexpected radar alert row: %v", alert)
	}

	// Radar unit order row carries team + x + y
	scan := radarOrderRow(&dota.CDOTAUserMsg_SpectatorPlayerUnitOrders{
		OrderType: proto.Int32(int32(dota.DotaunitorderT_DOTA_UNIT_ORDER_RADAR)),
		Position:  &dota.CMsgVector{X: proto.Float32(-1250), Y: proto.Float32(3400)},
	}, 725.0, 21750, int32(2), nil, nil)
	if scan["type"] != "DOTA_SCAN" || scan["team"] != int64(2) || scan["x"] != float64(-1250) || scan["y"] != float64(3400) {
		t.Fatalf("unexpected radar order row: %v", scan)
	}
}

func TestCombatRowNamesAndPresence(t *testing.T) {
	m := &dota.CMsgDOTACombatLogEntry{Type: dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_PURCHASE.Enum(), Timestamp: proto.Float32(90), AttackerName: proto.Uint32(1), TargetName: proto.Uint32(2), InflictorName: proto.Uint32(3), Value: proto.Uint32(4), LastHits: proto.Uint32(0), Networth: proto.Uint32(500), Gpm: proto.Uint32(300), Xpm: proto.Uint32(400), GoldReason: proto.Uint32(2), XpReason: proto.Uint32(3), BuildingType: proto.Uint32(1), IsTargetBuilding: proto.Bool(false)}
	names := map[uint32]string{1: "attacker", 2: "npc_dota_hero_hoodwink", 3: "inflictor", 4: "item_ward_dispenser"}
	row := combatRow(m, 12, 100, func(i uint32) string { return names[i] })
	if row["t"] != float64(-10) || row["value"] != uint32(4) {
		t.Fatal(row)
	}
	for key, want := range map[string]string{"attacker": names[1], "target": names[2], "inflictor": names[3], "value_name": names[4]} {
		if row[key] != want {
			t.Fatal(key, row)
		}
	}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	json.Unmarshal(b, &decoded)
	for _, key := range []string{"last_hits", "networth", "gpm", "xpm", "gold_reason", "xp_reason", "building_type", "is_target_building"} {
		if decoded[key] == nil {
			t.Fatal(key, string(b))
		}
	}
	if decoded["location_x"] != nil || decoded["location_y"] != nil {
		t.Fatal(string(b))
	}
}

func TestMatchMetadataAllowlist(t *testing.T) {
	m := &dota.CDOTAMatchMetadataFile{MatchId: proto.Uint64(9080127650), PrivateMetadata: []byte("PRIVATE_SENTINEL"), Metadata: &dota.CDOTAMatchMetadata{Teams: []*dota.CDOTAMatchMetadata_Team{{DotaTeam: proto.Uint32(2), Players: []*dota.CDOTAMatchMetadata_Team_Player{{PlayerSlot: proto.Uint32(0), TeamSlot: proto.Uint32(0), GamePlayerId: proto.Int32(0), GraphNetWorth: []float32{100, 200}, CampsStacked: proto.Uint32(2), Items: []*dota.CDOTAMatchMetadata_Team_ItemPurchase{{ItemId: proto.Int32(42), PurchaseTime: proto.Int32(-60)}}, InventorySnapshot: []*dota.CDOTAMatchMetadata_Team_InventorySnapshot{{GameTime: proto.Int32(600), LastHits: proto.Uint32(80), ItemId: []int32{999999}}}}}}, {}}}}
	row := matchMetadataRow(m)
	if row["match_id"] != uint64(9080127650) {
		t.Fatal("missing match identity")
	}
	players := row["players"].([]Row)
	if len(players) != 1 || len(players[0]["graph_net_worth"].([]float32)) != 2 {
		t.Fatal(row)
	}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"PRIVATE_SENTINEL", "999999", "steam", "player_name", "cosmetic"} {
		if strings.Contains(string(b), forbidden) {
			t.Fatal(string(b))
		}
	}
	if !strings.Contains(string(b), `"game_time":600`) || !strings.Contains(string(b), `"purchase_time":-60`) {
		t.Fatal(string(b))
	}
	if _, exists := matchMetadataRow(nil)["match_id"]; exists {
		t.Fatal("invented match identity")
	}
	if len(matchMetadataRow(nil)["players"].([]Row)) != 0 {
		t.Fatal("nil metadata")
	}
}

func TestMetadataHeroIdentityJoin(t *testing.T) {
	row := Row{"players": []Row{
		{"player_slot": proto.Uint32(132), "game_player_id": proto.Int32(9)},
		{"player_slot": proto.Uint32(0), "game_player_id": proto.Int32(0)},
		{"game_player_id": (*int32)(nil)},
	}}
	attachMetadataHeroes(row, map[int]string{9: "npc_dota_hero_night_stalker", 0: "npc_dota_hero_lion"})
	players := row["players"].([]Row)
	if players[0]["hero_key"] != "npc_dota_hero_night_stalker" || players[1]["hero_key"] != "npc_dota_hero_lion" || players[2]["hero_key"] != nil {
		t.Fatal(row)
	}
	if players[0]["hero_identity_source"] != "player_resource_selected_handle" {
		t.Fatal(row)
	}
}
