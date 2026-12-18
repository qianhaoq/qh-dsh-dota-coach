package main

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"dsh-dota-coach/extract/internal/manta"
	"github.com/dotabuff/manta/dota"
)

const (
	midwayExtractSchema = "dota2.ai/midway-extract@1"
	invalidEntityHandle = uint32(16777215)
	affixEntityPrefix   = "item_dark_carnival_affix_"
	relicEntityPrefix   = "item_dark_carnival_relic_"
	cogliacciAbilPrefix = "dark_carnival_cogliacci_"
)

var midwayBossUnits = map[string]string{
	"npc_dota_pugna_automaton":        "pugna",
	"npc_dota_tidehunter_automaton":   "tidehunter",
	"npc_dota_life_stealer_automaton": "life_stealer",
	"npc_dota_sven_automaton":         "sven",
	"npc_dota_lich_automaton":         "lich",
	"npc_dota_morphling_automaton":    "morphling",
	"npc_dota_boss_cogliacci":         "cogliacci",
}

func midwayBossKey(unit string) (string, bool) {
	key, ok := midwayBossUnits[unit]
	return key, ok
}

func isMidwayTrackedNonHeroUnit(unit string) bool {
	if _, ok := midwayBossUnits[unit]; ok {
		return true
	}
	return unit == "npc_dota_cogliacci_summon_box" || unit == "npc_dota_cogliacci_box_clown"
}

// decodeZigZagInt32 decodes a Source 2 ZigZag-encoded signed 32-bit integer
// stored in an unsigned field (used by m_nEldritchAffixID: 1 -> -1, 2k -> k).
func decodeZigZagInt32(raw uint64) int32 {
	u := uint32(raw)
	return int32(u>>1) ^ -int32(u&1)
}

func entityHandle(e *manta.Entity) uint32 {
	if e == nil {
		return invalidEntityHandle
	}
	return uint32(e.GetIndex()) | (uint32(e.GetSerial()) << 14)
}

func ownerPlayerID(e *manta.Entity) (int64, bool) {
	if e == nil {
		return -1, false
	}
	for _, field := range []string{"m_iPlayerOwnerID", "m_nPlayerOwnerID", "m_iPlayerID", "m_nPlayerID"} {
		if id, ok := asInt(e.Get(field)); ok && id >= 0 {
			return id, true
		}
	}
	return -1, false
}

func ownerEntityHandle(e *manta.Entity) (uint32, bool) {
	if e == nil {
		return invalidEntityHandle, false
	}
	if h, ok := e.GetUint32("m_hOwnerEntity"); ok && h != 0 && h != invalidEntityHandle {
		return h, true
	}
	return invalidEntityHandle, false
}

type affixManagerView interface {
	GetVectorLength(name string) (int, bool)
	GetUint32(name string) (uint32, bool)
}

type heroInventoryItem struct {
	Slot     int
	Handle   uint32
	Key      string
	Cooldown interface{}
	Charges  interface{}
}

type affixEntityView struct {
	EntityName     string
	Rank           interface{}
	EldritchRaw    uint64
	HasEldritch    bool
	PlayerOwnerID  int64
	HasPlayerOwner bool
	OwnerHandle    uint32
	HasOwnerHandle bool
}

// resolveAffixManagerItems maps a hero's equipped slots 0..5 through
// CDOTA_DarkCarnival_AffixManager.m_vecItemState and nested m_vecSocketState.
// Obsolete entries past current vector lengths are excluded; missing lengths,
// duplicated handles, owner mismatches, or unresolved nonempty handles fail
// closed with sockets = nil and explicit warnings.
func resolveAffixManagerItems(
	mgr affixManagerView,
	items []heroInventoryItem,
	heroSlot int64,
	heroHandle uint32,
	heroOwnerHandle uint32,
	lookupAffix func(uint32) (*affixEntityView, bool),
) ([]Row, []string) {
	warnings := []string{}
	warn := func(code string) {
		for _, w := range warnings {
			if w == code {
				return
			}
		}
		warnings = append(warnings, code)
	}

	itemIdxByHandle := map[uint32]int{}
	dupItemHandles := map[uint32]bool{}
	mgrReadable := false

	if mgr != nil {
		itemLen, hasLen := mgr.GetVectorLength("m_vecItemState")
		if !hasLen {
			warn("missing_item_state_length")
		} else {
			mgrReadable = true
			for idx := 0; idx < itemLen; idx++ {
				h, ok := mgr.GetUint32(fmt.Sprintf("m_vecItemState.%04d.m_hItem", idx))
				if !ok || h == 0 || h == invalidEntityHandle {
					continue
				}
				if _, exists := itemIdxByHandle[h]; exists {
					dupItemHandles[h] = true
					warn("duplicate_item_handle")
				} else {
					itemIdxByHandle[h] = idx
				}
			}
		}
	}

	seenAffixHandles := map[uint32]bool{}
	out := make([]Row, 0, len(items))

	for _, item := range items {
		row := Row{
			"slot":     item.Slot,
			"key":      item.Key,
			"cooldown": item.Cooldown,
			"charges":  item.Charges,
			"sockets":  nil,
		}
		if !mgrReadable || item.Handle == 0 || item.Handle == invalidEntityHandle {
			out = append(out, row)
			continue
		}
		if dupItemHandles[item.Handle] {
			out = append(out, row)
			continue
		}
		itemIdx, found := itemIdxByHandle[item.Handle]
		if !found {
			// Item has no matching manager entry -> sockets stays null.
			out = append(out, row)
			continue
		}
		sockPath := fmt.Sprintf("m_vecItemState.%04d.m_vecSocketState", itemIdx)
		sockLen, hasSockLen := mgr.GetVectorLength(sockPath)
		if !hasSockLen {
			warn("missing_socket_state_length")
			out = append(out, row)
			continue
		}
		sockets := make([]interface{}, 0, sockLen)
		valid := true
		itemSeenAffixes := map[uint32]bool{}
		for s := 0; s < sockLen; s++ {
			hAffix, ok := mgr.GetUint32(fmt.Sprintf("%s.%04d.m_hAffix", sockPath, s))
			if !ok || hAffix == invalidEntityHandle {
				sockets = append(sockets, nil)
				continue
			}
			if hAffix == 0 {
				warn("unresolved_affix_handle")
				valid = false
				break
			}
			if seenAffixHandles[hAffix] || itemSeenAffixes[hAffix] {
				warn("duplicate_affix_handle")
				valid = false
				break
			}
			affix, resolved := lookupAffix(hAffix)
			if !resolved || affix == nil || affix.EntityName == "" {
				warn("unresolved_affix_handle")
				valid = false
				break
			}
			if affix.HasPlayerOwner && heroSlot >= 0 {
				if affix.PlayerOwnerID != heroSlot {
					warn("affix_owner_mismatch")
					valid = false
					break
				}
			} else if affix.HasOwnerHandle && heroHandle != invalidEntityHandle {
				if affix.OwnerHandle != heroHandle && (heroOwnerHandle == invalidEntityHandle || affix.OwnerHandle != heroOwnerHandle) {
					warn("affix_owner_mismatch")
					valid = false
					break
				}
			}
			itemSeenAffixes[hAffix] = true
			socketRow := Row{
				"entity": affix.EntityName,
				"key":    strings.TrimPrefix(affix.EntityName, affixEntityPrefix),
				"rank":   affix.Rank,
			}
			if affix.HasEldritch {
				decoded := decodeZigZagInt32(affix.EldritchRaw)
				if decoded > 0 {
					socketRow["penalty"] = int64(decoded)
				} else {
					socketRow["penalty"] = nil
				}
			} else {
				socketRow["penalty"] = nil
			}
			sockets = append(sockets, socketRow)
		}
		if valid {
			for h := range itemSeenAffixes {
				seenAffixHandles[h] = true
			}
			row["sockets"] = sockets
		}
		out = append(out, row)
	}
	return out, warnings
}

type midwayBossWindow struct {
	Boss          string
	BossUnit      string
	FirstDamageTS float64
	LastDamageTS  float64
	DeathsTS      []float64
}

type midwayRelicRecord struct {
	Key          string
	EntityID     string
	FirstSeenTS  float64
	HasTime      bool
	OwnerSlot    interface{}
	OwnerHero    interface{}
	Attributable bool
}

type midwayTracker struct {
	parser *manta.Parser
	clock  *matchClock

	detected          bool
	matchID           uint64
	hasGameMode       bool
	gameMode          int32
	hasGameWinner     bool
	gameWinner        int32
	playbackTime      float64
	hasPlaybackTime   bool
	endTime           uint32
	hasEndTime        bool
	playerInfoCount   int
	difficulty        interface{}
	cogliacciAbilLvls map[string]int64
	gameState5TS      float64
	hasGameState5     bool

	rules        *manta.Entity
	resource     *manta.Entity
	affixManager *manta.Entity
	affixSeen    bool

	heroSlots  map[int]string // slot -> hero key (stripped npc_dota_hero_)
	heroUnits  map[int]string // slot -> npc_dota_hero_*
	heroEnts   map[int]*manta.Entity
	heroHandle map[int]uint32

	bossOrder       []string
	bossWindows     map[string]*midwayBossWindow
	bossContacts    []Row
	bossContactSeen map[string]bool
	lastEndKit      []Row
	lastEndKitTS    float64
	hasEndKit       bool
	relics          map[string]*midwayRelicRecord
	relicOrder      []string
	warnings        []string
}

func registerMidway(p *manta.Parser, clock *matchClock, onMatchID func(uint64) error) *midwayTracker {
	mt := &midwayTracker{
		parser:            p,
		clock:             clock,
		cogliacciAbilLvls: map[string]int64{},
		heroSlots:         map[int]string{},
		heroUnits:         map[int]string{},
		heroEnts:          map[int]*manta.Entity{},
		heroHandle:        map[int]uint32{},
		bossWindows:       map[string]*midwayBossWindow{},
		bossContacts:      []Row{},
		bossContactSeen:   map[string]bool{},
		relics:            map[string]*midwayRelicRecord{},
		relicOrder:        []string{},
		warnings:          []string{},
	}

	p.Callbacks.OnCDemoFileInfo(func(m *dota.CDemoFileInfo) error {
		if m.PlaybackTime != nil && isFinite(float64(m.GetPlaybackTime())) {
			mt.playbackTime = float64(m.GetPlaybackTime())
			mt.hasPlaybackTime = true
		}
		gi := m.GetGameInfo().GetDota()
		if gi == nil {
			return nil
		}
		if gi.MatchId != nil && gi.GetMatchId() != 0 {
			mt.matchID = gi.GetMatchId()
			if onMatchID != nil {
				if err := onMatchID(mt.matchID); err != nil {
					return err
				}
			}
		}
		if gi.GameMode != nil {
			mt.gameMode = gi.GetGameMode()
			mt.hasGameMode = true
			if mt.gameMode == 19 {
				mt.detected = true
			}
		}
		if gi.GameWinner != nil {
			mt.gameWinner = gi.GetGameWinner()
			mt.hasGameWinner = true
		}
		if gi.EndTime != nil {
			mt.endTime = gi.GetEndTime()
			mt.hasEndTime = true
		}
		mt.playerInfoCount = len(gi.GetPlayerInfo())
		return nil
	})

	p.OnEntity(func(e *manta.Entity, op manta.EntityOp) error {
		cls := e.GetClassName()
		if strings.Contains(strings.ToLower(cls), "gamerules") {
			mt.rules = e
			if diff, ok := asInt(e.Get("m_pGameRules.m_nCustomGameDifficulty")); ok && diff > 0 {
				mt.difficulty = diff
				mt.detected = true
			}
			return nil
		}
		if strings.Contains(cls, "PlayerResource") {
			mt.resource = e
			return nil
		}
		if cls == "CDOTA_DarkCarnival_AffixManager" {
			mt.detected = true
			mt.affixSeen = true
			if op.Flag(manta.EntityOpDeleted) {
				if mt.affixManager == e {
					mt.affixManager = nil
				}
			} else {
				mt.affixManager = e
			}
			return nil
		}
		if op.Flag(manta.EntityOpDeleted) {
			return nil
		}
		if !mt.detected && !strings.Contains(cls, "DarkCarnival") {
			return nil
		}
		if !strings.HasPrefix(cls, "CDOTA_Item") && !strings.HasPrefix(cls, "CDOTA_Ability") && !strings.Contains(cls, "DarkCarnival") {
			return nil
		}
		ename := entityName(p, e)
		if strings.HasPrefix(ename, cogliacciAbilPrefix) {
			mt.detected = true
			if lvl, ok := asInt(e.Get("m_iLevel")); ok && lvl > 0 {
				if prev, ok := mt.cogliacciAbilLvls[ename]; !ok || lvl > prev {
					mt.cogliacciAbilLvls[ename] = lvl
				}
			}
			return nil
		}
		if strings.HasPrefix(ename, affixEntityPrefix) {
			mt.detected = true
			return nil
		}
		if strings.HasPrefix(ename, relicEntityPrefix) {
			mt.detected = true
			mt.observeRelic(e, ename)
			return nil
		}
		return nil
	})

	p.Callbacks.OnCMsgDOTACombatLogEntry(func(m *dota.CMsgDOTACombatLogEntry) error {
		if m.Timestamp == nil {
			return nil
		}
		evType := m.GetType()
		if evType == dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GAME_STATE {
			if m.GetValue() == 5 && !mt.hasGameState5 {
				mt.gameState5TS = float64(m.GetTimestamp())
				mt.hasGameState5 = true
				if mt.detected {
					mt.clock.setFallbackStart(mt.gameState5TS, "combatlog_game_state_5")
				}
			}
			return nil
		}
		if evType != dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DAMAGE && evType != dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH {
			return nil
		}
		ts := float64(m.GetTimestamp())
		lookup := func(i uint32) string {
			n, _ := p.LookupStringByIndex("CombatLogNames", int32(i))
			return n
		}
		attacker := lookup(m.GetAttackerName())
		target := lookup(m.GetTargetName())

		if evType == dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DAMAGE {
			bossUnit := ""
			bossKey := ""
			nonIllusionHero := false
			if bk, ok := midwayBossKey(target); ok && m.GetIsAttackerHero() && !m.GetIsAttackerIllusion() {
				bossUnit, bossKey, nonIllusionHero = target, bk, true
			} else if bk, ok := midwayBossKey(attacker); ok && m.GetIsTargetHero() && !m.GetIsTargetIllusion() {
				bossUnit, bossKey, nonIllusionHero = attacker, bk, true
			}
			if nonIllusionHero && bossKey != "" {
				mt.detected = true
				if mt.hasGameState5 {
					mt.clock.setFallbackStart(mt.gameState5TS, "combatlog_game_state_5")
				}
				mt.refreshHeroes()
				win, exists := mt.bossWindows[bossKey]
				if !exists {
					win = &midwayBossWindow{
						Boss:          bossKey,
						BossUnit:      bossUnit,
						FirstDamageTS: ts,
						LastDamageTS:  ts,
					}
					mt.bossWindows[bossKey] = win
					mt.bossOrder = append(mt.bossOrder, bossKey)
				} else if ts > win.LastDamageTS {
					win.LastDamageTS = ts
				}
				if !mt.bossContactSeen[bossKey] {
					mt.bossContactSeen[bossKey] = true
					heroesSnap, warns := mt.snapshotHeroes()
					for _, w := range warns {
						mt.addWarning(w)
					}
					mt.bossContacts = append(mt.bossContacts, Row{
						"type":      "boss_contact",
						"boss":      bossKey,
						"boss_unit": bossUnit,
						"raw_ts":    ts,
						"tick":      p.Tick,
						"heroes":    heroesSnap,
					})
				}
			}
		}
		if m.GetType() == dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH {
			if bk, ok := midwayBossKey(target); ok {
				mt.detected = true
				win, exists := mt.bossWindows[bk]
				if !exists {
					win = &midwayBossWindow{
						Boss:          bk,
						BossUnit:      target,
						FirstDamageTS: ts,
						LastDamageTS:  ts,
					}
					mt.bossWindows[bk] = win
					mt.bossOrder = append(mt.bossOrder, bk)
				}
				win.DeathsTS = append(win.DeathsTS, ts)
				if bk == "cogliacci" {
					mt.refreshHeroes()
					snap, warns := mt.snapshotHeroes()
					for _, w := range warns {
						mt.addWarning(w)
					}
					mt.lastEndKit = snap
					mt.lastEndKitTS = ts
					mt.hasEndKit = true
				}
			}
		}
		return nil
	})

	p.Callbacks.OnCDemoPacket(func(_ *dota.CDemoPacket) error {
		if !mt.detected {
			return nil
		}
		if mt.hasGameState5 {
			mt.clock.setFallbackStart(mt.gameState5TS, "combatlog_game_state_5")
		}
		mt.refreshHeroes()
		if len(mt.heroEnts) > 0 && !mt.hasEndKit {
			// Keep a periodically refreshed snapshot in case the team wipes before Cogliacci dies.
			if mt.lastEndKit == nil || p.Tick%150 == 0 {
				snap, _ := mt.snapshotHeroes()
				if len(snap) > 0 {
					mt.lastEndKit = snap
					if gt, ok := mt.clock.now(); ok {
						if start, ok2 := mt.startTime(); ok2 {
							mt.lastEndKitTS = gt + start
						}
					}
				}
			}
		}
		return nil
	})

	return mt
}

func (mt *midwayTracker) addWarning(code string) {
	for _, w := range mt.warnings {
		if w == code {
			return
		}
	}
	mt.warnings = append(mt.warnings, code)
}

func (mt *midwayTracker) refreshHeroes() {
	if mt.resource == nil {
		return
	}
	for slot := 0; slot < 24; slot++ {
		h, ok := mt.resource.GetUint32(fmt.Sprintf("m_vecPlayerTeamData.%04d.m_hSelectedHero", slot))
		if !ok || h == 0 || h == invalidEntityHandle {
			continue
		}
		hero := mt.parser.FindEntityByHandle(uint64(h))
		if hero == nil {
			continue
		}
		mt.heroEnts[slot] = hero
		mt.heroHandle[slot] = h
		if idx, ok := hero.GetInt32("m_iUnitNameStringTableIndex"); ok {
			if unit, ok := mt.parser.LookupStringByIndex("UnitNames", idx); ok && strings.HasPrefix(unit, "npc_dota_hero_") {
				mt.heroUnits[slot] = unit
				mt.heroSlots[slot] = strings.TrimPrefix(unit, "npc_dota_hero_")
				continue
			}
		}
		if _, exists := mt.heroSlots[slot]; !exists {
			mt.heroSlots[slot] = snake(strings.TrimPrefix(hero.GetClassName(), "CDOTA_Unit_Hero_"))
		}
	}
}

func (mt *midwayTracker) observeRelic(e *manta.Entity, ename string) {
	mt.refreshHeroes()
	id := fmt.Sprintf("%d:%d", e.GetIndex(), e.GetSerial())
	key := strings.TrimPrefix(ename, relicEntityPrefix)
	rec, exists := mt.relics[id]
	if !exists {
		rec = &midwayRelicRecord{
			Key:      key,
			EntityID: id,
		}
		if gt, curTime, ok := mt.clock.nowWithCurTime(); ok {
			_ = gt
			rec.FirstSeenTS = curTime
			rec.HasTime = true
		}
		mt.relics[id] = rec
		mt.relicOrder = append(mt.relicOrder, id)
	}
	if rec.Attributable {
		return
	}
	if pid, ok := ownerPlayerID(e); ok {
		if heroKey, known := mt.heroSlots[int(pid)]; known {
			rec.OwnerSlot = pid
			rec.OwnerHero = heroKey
			rec.Attributable = true
			return
		}
	}
	if oh, ok := ownerEntityHandle(e); ok {
		matchedSlot := -1
		matches := 0
		for slot, hh := range mt.heroHandle {
			heroEnt := mt.heroEnts[slot]
			heroOwner, hasHeroOwner := ownerEntityHandle(heroEnt)
			if oh == hh || (hasHeroOwner && oh == heroOwner) {
				matchedSlot = slot
				matches++
			}
		}
		if matches == 1 && matchedSlot >= 0 {
			rec.OwnerSlot = matchedSlot
			rec.OwnerHero = mt.heroSlots[matchedSlot]
			rec.Attributable = true
		}
	}
}

func (mt *midwayTracker) lookupAffixView(h uint32) (*affixEntityView, bool) {
	ent := mt.parser.FindEntityByHandle(uint64(h))
	if ent == nil {
		return nil, false
	}
	ename := entityName(mt.parser, ent)
	view := &affixEntityView{
		EntityName: ename,
		Rank:       numeric(ent.Get("m_iLevel")),
	}
	if raw, ok := ent.GetUint32("m_nEldritchAffixID"); ok {
		view.EldritchRaw = uint64(raw)
		view.HasEldritch = true
	} else if raw64, ok := ent.GetUint64("m_nEldritchAffixID"); ok {
		view.EldritchRaw = raw64
		view.HasEldritch = true
	} else if rawInt, ok := asInt(ent.Get("m_nEldritchAffixID")); ok && rawInt >= 0 {
		view.EldritchRaw = uint64(rawInt)
		view.HasEldritch = true
	}
	if pid, ok := ownerPlayerID(ent); ok {
		view.PlayerOwnerID = pid
		view.HasPlayerOwner = true
	}
	if oh, ok := ownerEntityHandle(ent); ok {
		view.OwnerHandle = oh
		view.HasOwnerHandle = true
	}
	return view, true
}

func (mt *midwayTracker) snapshotHeroes() ([]Row, []string) {
	slots := make([]int, 0, len(mt.heroEnts))
	for slot := range mt.heroEnts {
		slots = append(slots, slot)
	}
	sort.Ints(slots)

	out := make([]Row, 0, len(slots))
	allWarns := []string{}
	for _, slot := range slots {
		hero := mt.heroEnts[slot]
		if hero == nil {
			continue
		}
		inv := make([]heroInventoryItem, 0, 6)
		for i := 0; i < 6; i++ {
			h, ok := hero.GetUint32(fmt.Sprintf("m_hItems.%04d", i))
			if !ok || h == 0 || h == invalidEntityHandle {
				continue
			}
			itemEnt := mt.parser.FindEntityByHandle(uint64(h))
			if itemEnt == nil {
				continue
			}
			iname := strings.TrimPrefix(entityName(mt.parser, itemEnt), "item_")
			inv = append(inv, heroInventoryItem{
				Slot:     i,
				Handle:   h,
				Key:      iname,
				Cooldown: numeric(itemEnt.Get("m_fCooldown")),
				Charges:  numeric(itemEnt.Get("m_iCurrentCharges")),
			})
		}
		var mgr affixManagerView
		if mt.affixManager != nil {
			mgr = mt.affixManager
		}
		heroOwner, hasOwner := ownerEntityHandle(hero)
		if !hasOwner {
			heroOwner = invalidEntityHandle
		}
		itemsRows, warns := resolveAffixManagerItems(
			mgr,
			inv,
			int64(slot),
			mt.heroHandle[slot],
			heroOwner,
			mt.lookupAffixView,
		)
		allWarns = append(allWarns, warns...)
		x, y, hasPos := pos(hero)
		var xv, yv interface{}
		if hasPos && isFinite(x) && isFinite(y) {
			xv = math.Round(x*10) / 10
			yv = math.Round(y*10) / 10
		}
		out = append(out, Row{
			"slot":       slot,
			"hero":       mt.heroSlots[slot],
			"hero_unit":  mt.heroUnits[slot],
			"hp":         numeric(hero.Get("m_iHealth")),
			"max_hp":     numeric(hero.Get("m_iMaxHealth")),
			"mana":       numeric(hero.Get("m_flMana")),
			"max_mana":   numeric(hero.Get("m_flMaxMana")),
			"level":      numeric(hero.Get("m_iCurrentLevel")),
			"life_state": numeric(hero.Get("m_lifeState")),
			"x":          xv,
			"y":          yv,
			"items":      itemsRows,
		})
	}
	return out, allWarns
}

func (mt *midwayTracker) startTime() (float64, bool) {
	if mt.hasGameState5 && mt.gameState5TS > 0 {
		return mt.gameState5TS, true
	}
	return mt.clock.startTime()
}

func (mt *midwayTracker) relTime(rawTS float64) interface{} {
	start, ok := mt.startTime()
	if !ok || !isFinite(rawTS) {
		return nil
	}
	return math.Round((rawTS-start)*100) / 100
}

func (mt *midwayTracker) isDarkCarnival() bool {
	return mt.detected
}

func (mt *midwayTracker) writeJSONL(w io.Writer, encode func(io.Writer, Row) error) (Row, error) {
	start, hasStart := mt.startTime()
	startSource := interface{}(nil)
	startVal := interface{}(nil)
	if mt.hasGameState5 && mt.gameState5TS > 0 {
		startSource = "combatlog_game_state_5"
		startVal = mt.gameState5TS
	} else if hasStart {
		startSource = "gamerules_start_time"
		startVal = start
	}

	var cogLevel interface{}
	if len(mt.cogliacciAbilLvls) > 0 {
		maxLvl := int64(0)
		for _, l := range mt.cogliacciAbilLvls {
			if l > maxLvl {
				maxLvl = l
			}
		}
		if maxLvl > 0 {
			cogLevel = maxLvl
		}
	}

	slots := make([]int, 0, len(mt.heroSlots))
	for s := range mt.heroSlots {
		slots = append(slots, s)
	}
	sort.Ints(slots)
	heroList := make([]Row, 0, len(slots))
	for _, s := range slots {
		heroList = append(heroList, Row{
			"slot":      s,
			"hero":      mt.heroSlots[s],
			"hero_unit": mt.heroUnits[s],
		})
	}

	var matchIDVal, gameModeVal, gameWinnerVal, playbackVal, endTimeVal interface{}
	if mt.matchID != 0 {
		matchIDVal = mt.matchID
	}
	if mt.hasGameMode {
		gameModeVal = mt.gameMode
	}
	if mt.hasGameWinner {
		gameWinnerVal = mt.gameWinner
	}
	if mt.hasPlaybackTime {
		playbackVal = math.Round(mt.playbackTime*100) / 100
	}
	if mt.hasEndTime {
		endTimeVal = mt.endTime
	}

	metaRow := Row{
		"type":                    "meta",
		"schema":                  midwayExtractSchema,
		"match_id":                matchIDVal,
		"game_mode":               gameModeVal,
		"game_winner":             gameWinnerVal,
		"difficulty":              mt.difficulty,
		"cogliacci_ability_level": cogLevel,
		"cogliacci_ability_count": len(mt.cogliacciAbilLvls),
		"game_start_source":       startSource,
		"game_start_time":         startVal,
		"playback_time":           playbackVal,
		"end_time":                endTimeVal,
		"player_count":            len(heroList),
		"heroes":                  heroList,
		"affix_manager_seen":      mt.affixSeen,
		"warnings":                mt.warnings,
	}
	if err := encode(w, metaRow); err != nil {
		return nil, err
	}

	for _, contact := range mt.bossContacts {
		row := clone(contact)
		if raw, ok := row["raw_ts"].(float64); ok {
			row["t"] = mt.relTime(raw)
			delete(row, "raw_ts")
		} else {
			row["t"] = nil
		}
		if err := encode(w, row); err != nil {
			return nil, err
		}
	}

	for _, bossKey := range mt.bossOrder {
		win := mt.bossWindows[bossKey]
		deaths := make([]interface{}, 0, len(win.DeathsTS))
		for _, dt := range win.DeathsTS {
			deaths = append(deaths, mt.relTime(dt))
		}
		var deathT interface{}
		if len(deaths) > 0 {
			deathT = deaths[len(deaths)-1]
		}
		if err := encode(w, Row{
			"type":           "boss_window",
			"boss":           win.Boss,
			"boss_unit":      win.BossUnit,
			"first_damage_t": mt.relTime(win.FirstDamageTS),
			"last_damage_t":  mt.relTime(win.LastDamageTS),
			"deaths_t":       deaths,
			"death_t":        deathT,
			"killed":         len(deaths) > 0,
		}); err != nil {
			return nil, err
		}
	}

	for _, id := range mt.relicOrder {
		rec := mt.relics[id]
		var tVal interface{}
		if rec.HasTime {
			tVal = mt.relTime(rec.FirstSeenTS)
		}
		if err := encode(w, Row{
			"type":         "relic",
			"key":          rec.Key,
			"entity_id":    rec.EntityID,
			"t":            tVal,
			"owner_slot":   rec.OwnerSlot,
			"owner_hero":   rec.OwnerHero,
			"attributable": rec.Attributable,
		}); err != nil {
			return nil, err
		}
	}

	if len(mt.lastEndKit) > 0 {
		var endT interface{}
		if mt.lastEndKitTS > 0 {
			endT = mt.relTime(mt.lastEndKitTS)
		}
		if err := encode(w, Row{
			"type":   "end_kit",
			"t":      endT,
			"heroes": mt.lastEndKit,
		}); err != nil {
			return nil, err
		}
	}

	return Row{
		"schema":             midwayExtractSchema,
		"difficulty":         mt.difficulty,
		"boss_contacts":      len(mt.bossContacts),
		"boss_windows":       len(mt.bossOrder),
		"relics":             len(mt.relicOrder),
		"affix_manager_seen": mt.affixSeen,
		"warnings":           len(mt.warnings),
	}, nil
}
