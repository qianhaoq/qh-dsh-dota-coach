package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dotabuff/manta/dota"
)

type fakeAffixManager struct {
	lengths map[string]int
	handles map[string]uint32
}

func (f *fakeAffixManager) GetVectorLength(name string) (int, bool) {
	n, ok := f.lengths[name]
	return n, ok
}

func (f *fakeAffixManager) GetUint32(name string) (uint32, bool) {
	h, ok := f.handles[name]
	return h, ok
}

func TestDecodeZigZagInt32(t *testing.T) {
	cases := []struct {
		raw  uint64
		want int32
	}{
		{0, 0},
		{1, -1},
		{2, 1},
		{3, -2},
		{25986, 12993}, // eldritch_move_speed
		{26016, 13008}, // eldritch_item_gold_cost
		{26104, 13052}, // eldritch_all_stats
	}
	for _, c := range cases {
		if got := decodeZigZagInt32(c.raw); got != c.want {
			t.Fatalf("decodeZigZagInt32(%d) = %d, want %d", c.raw, got, c.want)
		}
	}
}

func TestKeepCombatEntryRetainsDarkCarnivalBossDeathsAndGameState5(t *testing.T) {
	names := []string{
		"",
		"npc_dota_boss_cogliacci",
		"npc_dota_sven_automaton",
		"npc_dota_cogliacci_summon_box",
		"npc_dota_cogliacci_box_clown",
		"npc_dota_creep_badguys_melee",
	}
	lookup := func(i uint32) string {
		if int(i) < len(names) {
			return names[i]
		}
		return ""
	}
	deathType := dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH
	for idx := uint32(1); idx <= 4; idx++ {
		target := idx
		entry := &dota.CMsgDOTACombatLogEntry{Type: &deathType, TargetName: &target}
		if !keepCombatEntry(entry, lookup) {
			t.Fatalf("expected Midway death for %s to be retained", names[idx])
		}
	}
	creep := uint32(5)
	if keepCombatEntry(&dota.CMsgDOTACombatLogEntry{Type: &deathType, TargetName: &creep}, lookup) {
		t.Fatal("ordinary non-hero creep death should not be retained")
	}

	gsType := dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GAME_STATE
	v5 := uint32(5)
	v4 := uint32(4)
	if !keepCombatEntry(&dota.CMsgDOTACombatLogEntry{Type: &gsType, Value: &v5}, lookup) {
		t.Fatal("expected GAME_STATE 5 to be retained")
	}
	if keepCombatEntry(&dota.CMsgDOTACombatLogEntry{Type: &gsType, Value: &v4}, lookup) {
		t.Fatal("unexpected GAME_STATE 4 retained")
	}
}

func TestResolveAffixManagerItemsStrictValidation(t *testing.T) {
	mgr := &fakeAffixManager{
		lengths: map[string]int{
			"m_vecItemState":                   2, // slot 2 below is obsolete and MUST be ignored
			"m_vecItemState.0000.m_vecSocketState": 3, // slot 3 below is obsolete and MUST be ignored
			"m_vecItemState.0001.m_vecSocketState": 1,
		},
		handles: map[string]uint32{
			"m_vecItemState.0000.m_hItem":                        5001,
			"m_vecItemState.0000.m_vecSocketState.0000.m_hAffix": 9001,
			"m_vecItemState.0000.m_vecSocketState.0001.m_hAffix": invalidEntityHandle, // empty socket
			"m_vecItemState.0000.m_vecSocketState.0002.m_hAffix": 9002,
			// Obsolete socket slot past length 3 — must NOT be read:
			"m_vecItemState.0000.m_vecSocketState.0003.m_hAffix": 9999,
			"m_vecItemState.0001.m_hItem":                        5002,
			"m_vecItemState.0001.m_vecSocketState.0000.m_hAffix": 9003,
			// Obsolete item slot past length 2 (duplicate handle!) — must NOT trigger duplicate warning:
			"m_vecItemState.0002.m_hItem": 5001,
		},
	}

	affixes := map[uint32]*affixEntityView{
		9001: {
			EntityName:     "item_dark_carnival_affix_sniper_assassinate_damage",
			Rank:           int64(4),
			EldritchRaw:    25986, // 2*12993
			HasEldritch:    true,
			PlayerOwnerID:  1,
			HasPlayerOwner: true,
		},
		9002: {
			EntityName:     "item_dark_carnival_affix_all_stats",
			Rank:           int64(2),
			EldritchRaw:    1, // decodes to -1 -> no penalty
			HasEldritch:    true,
			PlayerOwnerID:  1,
			HasPlayerOwner: true,
		},
		9003: {
			EntityName:     "item_dark_carnival_affix_spell_amp",
			Rank:           int64(3),
			EldritchRaw:    1,
			HasEldritch:    true,
			PlayerOwnerID:  2, // WRONG OWNER!
			HasPlayerOwner: true,
		},
	}

	items := []heroInventoryItem{
		{Slot: 0, Handle: 5001, Key: "ultimate_scepter"},
		{Slot: 1, Handle: 5002, Key: "octarine_core"},
		{Slot: 2, Handle: 5003, Key: "dark_carnival_fragile_egg"}, // no manager entry -> nil
	}

	rows, warns := resolveAffixManagerItems(mgr, items, 1, 777, 888, func(h uint32) (*affixEntityView, bool) {
		v, ok := affixes[h]
		return v, ok
	})
	if len(rows) != 3 {
		t.Fatalf("expected 3 item rows, got %d", len(rows))
	}
	// Item 0: 3 sockets (valid + nil empty + valid with no penalty), obsolete slot 3 excluded
	s0, ok := rows[0]["sockets"].([]interface{})
	if !ok || len(s0) != 3 {
		t.Fatalf("item 0 sockets want len 3, got %#v", rows[0]["sockets"])
	}
	sock0 := s0[0].(Row)
	if sock0["key"] != "sniper_assassinate_damage" || sock0["rank"] != int64(4) || sock0["penalty"] != int64(12993) {
		t.Fatalf("unexpected socket 0: %#v", sock0)
	}
	if s0[1] != nil {
		t.Fatalf("expected empty socket nil at index 1, got %#v", s0[1])
	}
	sock2 := s0[2].(Row)
	if sock2["key"] != "all_stats" || sock2["penalty"] != nil {
		t.Fatalf("expected no penalty (nil) for raw 1, got %#v", sock2)
	}
	// Item 1: rejected for owner mismatch -> sockets MUST be nil
	if rows[1]["sockets"] != nil {
		t.Fatalf("owner mismatch must fail closed with nil sockets, got %#v", rows[1]["sockets"])
	}
	// Item 2: no manager entry -> sockets MUST be nil
	if rows[2]["sockets"] != nil {
		t.Fatalf("missing manager entry must stay nil, got %#v", rows[2]["sockets"])
	}
	if len(warns) != 1 || warns[0] != "affix_owner_mismatch" {
		t.Fatalf("unexpected warnings: %#v", warns)
	}
}

func TestResolveAffixManagerFailClosedOnMissingLengthAndDuplicates(t *testing.T) {
	// Missing m_vecItemState length -> all sockets nil + warning
	missingMgr := &fakeAffixManager{lengths: map[string]int{}, handles: map[string]uint32{}}
	rows, warns := resolveAffixManagerItems(missingMgr, []heroInventoryItem{{Slot: 0, Handle: 1, Key: "boots"}}, 0, 10, 20, nil)
	if rows[0]["sockets"] != nil || len(warns) != 1 || warns[0] != "missing_item_state_length" {
		t.Fatalf("missing length must fail closed: rows=%#v warns=%#v", rows, warns)
	}

	// Duplicate live m_hItem handle -> fails closed
	dupMgr := &fakeAffixManager{
		lengths: map[string]int{
			"m_vecItemState":                       2,
			"m_vecItemState.0000.m_vecSocketState": 1,
			"m_vecItemState.0001.m_vecSocketState": 1,
		},
		handles: map[string]uint32{
			"m_vecItemState.0000.m_hItem": 7001,
			"m_vecItemState.0001.m_hItem": 7001,
		},
	}
	rows, warns = resolveAffixManagerItems(dupMgr, []heroInventoryItem{{Slot: 0, Handle: 7001, Key: "boots"}}, 0, 10, 20, nil)
	if rows[0]["sockets"] != nil || len(warns) != 1 || warns[0] != "duplicate_item_handle" {
		t.Fatalf("duplicate item handle must fail closed: rows=%#v warns=%#v", rows, warns)
	}

	// Unresolved non-empty affix handle -> fails closed
	unresMgr := &fakeAffixManager{
		lengths: map[string]int{
			"m_vecItemState":                       1,
			"m_vecItemState.0000.m_vecSocketState": 1,
		},
		handles: map[string]uint32{
			"m_vecItemState.0000.m_hItem":                        7002,
			"m_vecItemState.0000.m_vecSocketState.0000.m_hAffix": 8888,
		},
	}
	rows, warns = resolveAffixManagerItems(unresMgr, []heroInventoryItem{{Slot: 0, Handle: 7002, Key: "boots"}}, 0, 10, 20, func(uint32) (*affixEntityView, bool) {
		return nil, false
	})
	if rows[0]["sockets"] != nil || len(warns) != 1 || warns[0] != "unresolved_affix_handle" {
		t.Fatalf("unresolved affix handle must fail closed: rows=%#v warns=%#v", rows, warns)
	}
}

func TestMidwayJSONLSerializationAndPvPIsolation(t *testing.T) {
	mt := &midwayTracker{
		clock:             &matchClock{interval: 1.0 / 30, basis: newClockBasis()},
		detected:          true,
		matchID:           9142103400,
		hasGameMode:       true,
		gameMode:          19,
		hasGameWinner:     true,
		gameWinner:        2,
		difficulty:        int64(5),
		cogliacciAbilLvls: map[string]int64{"dark_carnival_cogliacci_wheel": 5, "dark_carnival_cogliacci_box": 5},
		gameState5TS:      100.0,
		hasGameState5:     true,
		affixSeen:         true,
		heroSlots:         map[int]string{0: "sniper", 1: "gyrocopter", 2: "snapfire", 3: "legion_commander"},
		heroUnits:         map[int]string{0: "npc_dota_hero_sniper", 1: "npc_dota_hero_gyrocopter", 2: "npc_dota_hero_snapfire", 3: "npc_dota_hero_legion_commander"},
		bossOrder:         []string{"sven", "cogliacci"},
		bossWindows: map[string]*midwayBossWindow{
			"sven":      {Boss: "sven", BossUnit: "npc_dota_sven_automaton", FirstDamageTS: 1382.0, LastDamageTS: 1470.5, DeathsTS: []float64{1470.5}},
			"cogliacci": {Boss: "cogliacci", BossUnit: "npc_dota_boss_cogliacci", FirstDamageTS: 2290.0, LastDamageTS: 2815.0, DeathsTS: []float64{2815.0}},
		},
		bossContacts: []Row{
			{"type": "boss_contact", "boss": "sven", "boss_unit": "npc_dota_sven_automaton", "raw_ts": 1382.0, "tick": uint32(41460), "heroes": []Row{}},
		},
		relicOrder: []string{"10:1", "11:2"},
		relics: map[string]*midwayRelicRecord{
			"10:1": {Key: "training_scope", EntityID: "10:1", FirstSeenTS: 120.0, HasTime: true, OwnerSlot: 0, OwnerHero: "sniper", Attributable: true},
			"11:2": {Key: "unclaimed_relic", EntityID: "11:2", FirstSeenTS: 130.0, HasTime: true, OwnerSlot: nil, OwnerHero: nil, Attributable: false},
		},
		lastEndKit:   []Row{{"slot": 0, "hero": "sniper", "items": []Row{}}},
		lastEndKitTS: 2815.0,
		warnings:     []string{},
	}

	var buf bytes.Buffer
	encode := func(w io.Writer, r Row) error {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	summary, err := mt.writeJSONL(&buf, encode)
	if err != nil {
		t.Fatal(err)
	}
	if summary["difficulty"] != int64(5) || summary["boss_contacts"] != 1 || summary["boss_windows"] != 2 || summary["relics"] != 2 {
		t.Fatalf("unexpected midway summary: %#v", summary)
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 7 { // meta + 1 contact + 2 windows + 2 relics + end_kit
		t.Fatalf("expected 7 JSONL lines, got %d:\n%s", len(lines), buf.String())
	}
	var firstContact map[string]interface{}
	if err := json.Unmarshal([]byte(lines[1]), &firstContact); err != nil {
		t.Fatal(err)
	}
	if firstContact["t"] != float64(1282) {
		t.Fatalf("boss_contact t want 1282 (1382 - 100), got %#v", firstContact["t"])
	}
	var unattrRelic map[string]interface{}
	if err := json.Unmarshal([]byte(lines[5]), &unattrRelic); err != nil {
		t.Fatal(err)
	}
	if unattrRelic["attributable"] != false || unattrRelic["owner_slot"] != nil {
		t.Fatalf("unattributable relic must keep owner_slot nil: %#v", unattrRelic)
	}

	// Verify PvP isolation: tiny.dem MUST NOT create trace/midway.jsonl or midway summary key.
	out := filepath.Join(t.TempDir(), "pvp")
	sum, err := captureRunStdout(t, []string{filepath.Join("..", "fixtures", "tiny.dem"), out})
	if err != nil {
		t.Fatalf("tiny.dem run failed: %v", err)
	}
	if _, hasMidway := sum["midway"]; hasMidway {
		t.Fatalf("PvP summary must not include midway key: %#v", sum)
	}
	if _, err := os.Stat(filepath.Join(out, "trace", "midway.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("PvP run must not emit trace/midway.jsonl: err=%v", err)
	}
}
