package main

import (
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"

	"dsh-dota-coach/extract/internal/manta"
	"github.com/dotabuff/manta/dota"
)

const tacticalVersion = 5

var camelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func snake(s string) string { return strings.ToLower(camelBoundary.ReplaceAllString(s, `${1}_${2}`)) }
func numeric(v interface{}) interface{} {
	if v == nil {
		return nil
	}
	switch n := v.(type) {
	case float32:
		if !math.IsNaN(float64(n)) && !math.IsInf(float64(n), 0) {
			return float64(n)
		}
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n
		}
	default:
		if n, ok := asInt(v); ok {
			return n
		}
	}
	return nil
}
func numericFloat(v interface{}) (float64, bool) {
	switch n := numeric(v).(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	}
	return 0, false
}
func entityGetter(e *manta.Entity) func(string) interface{} {
	if e == nil {
		return nil
	}
	return e.Get
}
func gameClock(serverTick uint32, interval float64, rules *manta.Entity) (float64, bool) {
	if rules == nil || serverTick == 0 {
		return 0, false
	}
	start, ok := numeric(rules.Get("m_pGameRules.m_flGameStartTime")).(float64)
	if !ok || start <= 0 {
		return 0, false
	}
	paused, ok := asInt(rules.Get("m_pGameRules.m_nTotalPausedTicks"))
	if !ok {
		return 0, false
	}
	isPaused, _ := rules.Get("m_pGameRules.m_bGamePaused").(bool)
	pauseStart, _ := asInt(rules.Get("m_pGameRules.m_nPauseStartTick"))
	return clockFromTicks(serverTick, interval, start, paused, isPaused, pauseStart)
}
func clockFromTicks(serverTick uint32, interval, start float64, paused int64, isPaused bool, pauseStart int64) (float64, bool) {
	if serverTick == 0 || interval <= 0 || start <= 0 || paused < 0 {
		return 0, false
	}
	ticks := int64(serverTick) - paused
	if isPaused {
		if pauseStart <= 0 || pauseStart > int64(serverTick) {
			return 0, false
		}
		ticks -= int64(serverTick) - pauseStart
	}
	return float64(ticks)*interval - start, true
}

// Source: SteamTracking/GameTracking-Dota2 DumpSource2/schemas/client/modifierstate.h.
// These are state observations, not a complete permission-to-cast model.
func controlStates(value interface{}) interface{} {
	if value == nil {
		return nil
	}
	var bits uint64
	switch v := value.(type) {
	case uint64:
		bits = v
	case uint32:
		bits = uint64(v)
	case int64:
		bits = uint64(v)
	case int32:
		bits = uint64(v)
	default:
		return nil
	}
	fields := map[string]uint{"rooted": 0, "silenced": 3, "muted": 4, "stunned": 5, "hexed": 6, "nightmared": 11, "command_restricted": 20, "out_of_game": 33, "feared": 47, "taunted": 48, "debuff_immune": 56}
	out := Row{}
	for name, bit := range fields {
		out[name] = bits&(uint64(1)<<bit) != 0
	}
	return out
}
func entityName(p *manta.Parser, e *manta.Entity) string {
	if i, ok := e.GetInt32("m_pEntity.m_nameStringTableIndex"); ok {
		if n, ok := p.LookupStringByIndex("EntityNames", i); ok && n != "" {
			return n
		}
	}
	return snake(strings.TrimPrefix(strings.TrimPrefix(e.GetClassName(), "CDOTA_Ability_"), "CDOTA_Item_"))
}

// shouldSkipHandle omits generic placeholder slots and unlearned talent slots
// while preserving learned talents (special_bonus* with m_iLevel > 0).
func shouldSkipHandle(name string, level interface{}) bool {
	if strings.Contains(name, "generic_hidden") {
		return true
	}
	if strings.Contains(name, "special_bonus") {
		lvl, ok := asInt(level)
		return !ok || lvl <= 0
	}
	return false
}

func handles(p *manta.Parser, e *manta.Entity, prefix string, count int) []Row {
	out := []Row{}
	for i := 0; i < count; i++ {
		h, ok := e.GetUint32(fmt.Sprintf("%s.%04d", prefix, i))
		if !ok || h == 16777215 {
			continue
		}
		a := p.FindEntityByHandle(uint64(h))
		if a == nil {
			continue
		}
		name := entityName(p, a)
		lvlVal := a.Get("m_iLevel")
		if shouldSkipHandle(name, lvlVal) {
			continue
		}
		out = append(out, Row{"slot": i, "name": name, "level": numeric(lvlVal), "cooldown": numeric(a.Get("m_fCooldown")), "mana_cost": numeric(a.Get("m_iManaCost")), "charges": numeric(a.Get("m_iCurrentCharges")), "ability_charges": numeric(a.Get("m_nAbilityCurrentCharges")), "in_phase": a.Get("m_bInAbilityPhase"), "channel_start": numeric(a.Get("m_flChannelStartTime")), "cooldown_frozen": a.Get("m_bFrozenCooldown"), "castability": "not_inferred"})
	}
	return out
}

// resolveTeamSlot maps a PlayerResource player index + team (2=Radiant, 3=Dire)
// to the 0..4 slot inside CDOTA_DataRadiant / CDOTA_DataDire m_vecDataTeam.
func resolveTeamSlot(resourceGet func(string) interface{}, player int, team int64) (int, bool) {
	if team != 2 && team != 3 {
		return -1, false
	}
	if resourceGet != nil && player >= 0 {
		for _, key := range []string{
			fmt.Sprintf("m_vecPlayerTeamData.%04d.m_iTeamSlot", player),
			fmt.Sprintf("m_vecPlayerData.%04d.m_iTeamSlot", player),
		} {
			if slot, ok := asInt(resourceGet(key)); ok && slot >= 0 && slot < 5 {
				return int(slot), true
			}
		}
	}
	if team == 2 && player >= 0 && player < 5 {
		return player, true
	}
	if team == 3 && player >= 5 && player < 10 {
		return player - 5, true
	}
	return -1, false
}

func resolvePlayerTeam(resourceGet func(string) interface{}, player int) (int64, bool) {
	if player < 0 {
		return 0, false
	}
	if resourceGet != nil {
		if tm, ok := asInt(resourceGet(fmt.Sprintf("m_vecPlayerData.%04d.m_iPlayerTeam", player))); ok && (tm == 2 || tm == 3) {
			return tm, true
		}
	}
	if player >= 0 && player < 5 {
		return 2, true
	}
	if player >= 5 && player < 10 {
		return 3, true
	}
	return 0, false
}

// buybackCooldown converts Source 2 GameTime_t m_flBuybackCooldownTime into
// remaining cooldown seconds relative to pause-adjusted curTime (clamped >= 0).
// Missing or invalid timestamps stay nil (unknown is never 0).
func buybackCooldown(val interface{}, curTime float64, curTimeKnown bool) interface{} {
	if !curTimeKnown || val == nil || !isFinite(curTime) {
		return nil
	}
	until, ok := numericFloat(val)
	if !ok {
		return nil
	}
	rem := until - curTime
	if rem < 0 {
		rem = 0
	}
	return math.Round(rem*100) / 100
}

func facetValue(resourceGet, heroGet func(string) interface{}, player int) interface{} {
	check := func(v interface{}) (interface{}, bool) {
		if v == nil {
			return nil, false
		}
		if u, ok := v.(uint64); ok {
			return u, true
		}
		if n, ok := asInt(v); ok {
			return n, true
		}
		return nil, false
	}
	if resourceGet != nil && player >= 0 {
		for _, key := range []string{
			fmt.Sprintf("m_vecPlayerTeamData.%04d.m_iSelectedHeroVariant", player),
			fmt.Sprintf("m_vecPlayerTeamData.%04d.m_nSelectedHeroFacet", player),
		} {
			if v, ok := check(resourceGet(key)); ok {
				return v
			}
		}
	}
	if heroGet != nil {
		if v, ok := check(heroGet("m_iHeroFacetKey")); ok {
			return v
		}
	}
	return nil
}

func heroV5Fields(heroGet, resourceGet, dataGet func(string) interface{}, player int, team int64, curTime float64, curTimeKnown bool) (xp, reliableGold, unreliableGold, buybackCD, facet interface{}) {
	if heroGet != nil {
		xp = numeric(heroGet("m_iCurrentXP"))
	}
	if dataGet != nil {
		if slot, ok := resolveTeamSlot(resourceGet, player, team); ok {
			prefix := fmt.Sprintf("m_vecDataTeam.%04d.", slot)
			if xp == nil {
				xp = numeric(dataGet(prefix + "m_iTotalEarnedXP"))
			}
			reliableGold = numeric(dataGet(prefix + "m_iReliableGold"))
			unreliableGold = numeric(dataGet(prefix + "m_iUnreliableGold"))
			buybackCD = buybackCooldown(dataGet(prefix+"m_flBuybackCooldownTime"), curTime, curTimeKnown)
		}
	}
	facet = facetValue(resourceGet, heroGet, player)
	return
}

func wardDeletedRow(base Row, gt float64, get func(string) interface{}) Row {
	gone := clone(base)
	gone["t"] = gt
	gone["event"] = "deleted"
	if get != nil {
		gone["hp"] = numeric(get("m_iHealth"))
		gone["max_hp"] = numeric(get("m_iMaxHealth"))
	} else {
		gone["hp"] = nil
		gone["max_hp"] = nil
	}
	return gone
}

func glyphCooldown(get func(string) interface{}, team int) (float64, bool) {
	if get == nil {
		return 0, false
	}
	var keys []string
	switch team {
	case 2:
		keys = []string{
			"m_pGameRules.m_flGlyphCooldownRadiant",
			"m_pGameRules.m_fGoodGlyphCooldown",
			"m_pGameRules.m_flGlyphCooldowns.0002",
		}
	case 3:
		keys = []string{
			"m_pGameRules.m_flGlyphCooldownDire",
			"m_pGameRules.m_fBadGlyphCooldown",
			"m_pGameRules.m_flGlyphCooldowns.0003",
		}
	default:
		return 0, false
	}
	for _, key := range keys {
		if v, ok := numericFloat(get(key)); ok {
			return v, true
		}
	}
	return 0, false
}

type glyphTracker struct {
	seen [2]bool
	prev [2]float64
}

func (g *glyphTracker) observe(get func(string) interface{}, gt float64, clockKnown bool, tick uint32) []Row {
	var emitted []Row
	teams := [2]int{2, 3}
	for idx, team := range teams {
		val, ok := glyphCooldown(get, team)
		if !ok {
			continue
		}
		if !g.seen[idx] {
			g.seen[idx] = true
			g.prev[idx] = val
			continue
		}
		if val > g.prev[idx]+1.0 && val > 0 && clockKnown {
			emitted = append(emitted, Row{
				"t":    gt,
				"tick": tick,
				"type": "DOTA_GLYPH",
				"team": team,
			})
		}
		g.prev[idx] = val
	}
	return emitted
}

func radarAlertRow(m *dota.CDOTAUserMsg_RadarAlert, gt float64, tick uint32, resourceGet func(string) interface{}) Row {
	var playerID interface{}
	var team interface{}
	if m != nil && m.PlayerId != nil {
		pid := m.GetPlayerId()
		playerID = pid
		if tm, ok := resolvePlayerTeam(resourceGet, int(pid)); ok {
			team = tm
		}
	}
	var negative interface{}
	if m != nil && m.Negative != nil {
		negative = m.GetNegative()
	}
	return Row{
		"t":         gt,
		"tick":      tick,
		"type":      "DOTA_RADAR_ALERT",
		"team":      team,
		"player_id": playerID,
		"negative":  negative,
		"x":         nil,
		"y":         nil,
	}
}

func radarOrderRow(m *dota.CDOTAUserMsg_SpectatorPlayerUnitOrders, gt float64, tick uint32, teamVal, playerVal interface{}, resourceGet func(string) interface{}) Row {
	var team interface{}
	if tm, ok := asInt(teamVal); ok && (tm == 2 || tm == 3) {
		team = tm
	} else if pid, ok := asInt(playerVal); ok {
		if tm, ok := resolvePlayerTeam(resourceGet, int(pid)); ok {
			team = tm
		}
	}
	var x, y interface{}
	if m != nil && m.Position != nil {
		if m.Position.X != nil {
			x = numeric(m.Position.GetX())
		}
		if m.Position.Y != nil {
			y = numeric(m.Position.GetY())
		}
	}
	return Row{
		"t":    gt,
		"tick": tick,
		"type": "DOTA_SCAN",
		"team": team,
		"x":    x,
		"y":    y,
	}
}

// Visibility observations are valid at the event instant, never continuous vision.
func registerTactical(p *manta.Parser, states, events, wardOutput, waveOutput io.Writer, encode func(io.Writer, Row) error, current *matchClock) *Row {
	summary := Row{
		"version":             tacticalVersion,
		"visibility_verified": false,
		"clock":               "server_tick_pause_adjusted",
		"sample_seconds":      0.25,
		"visibility":          "event_observations_or_entity_mask; unknown_between_observations",
		"cooldown_semantics":  "remaining_seconds",
		"states":              0,
		"events":              0,
		"waves":               0,
	}
	var rules, resource, dataRadiant, dataDire *manta.Entity
	heroes := map[string]*manta.Entity{}
	laneCreeps := map[string]*manta.Entity{}
	var tick uint32
	interval := 1.0 / 30.0
	next := uint32(0)
	samples, nevents, nwaves := 0, 0, 0
	wards := map[string]Row{}
	glyphs := &glyphTracker{}
	waves := &waveSampler{}

	type pendingCombat struct {
		entry *dota.CMsgDOTACombatLogEntry
		tick  uint32
	}
	pending := []pendingCombat{}
	lookupCombatName := func(i uint32) string { n, _ := p.LookupStringByIndex("CombatLogNames", int32(i)); return n }
	flushCombat := func() error {
		if len(pending) == 0 {
			return nil
		}
		start, ok := current.startTime()
		if !ok || start <= 0 {
			return nil
		}
		for _, event := range pending {
			row := combatRow(event.entry, event.tick, start, lookupCombatName)
			current.observeEnd(row)
			if err := encode(events, row); err != nil {
				return err
			}
			nevents++
		}
		clear(pending)
		pending = pending[:0]
		summary["events"] = nevents
		return nil
	}

	p.Callbacks.OnCSVCMsg_ServerInfo(func(m *dota.CSVCMsg_ServerInfo) error {
		if m.GetTickInterval() > 0 {
			interval = float64(m.GetTickInterval())
			current.interval = interval
		}
		return nil
	})
	p.Callbacks.OnCNETMsg_Tick(func(m *dota.CNETMsg_Tick) error { tick = m.GetTick(); current.tick = tick; return nil })
	p.OnEntity(func(e *manta.Entity, op manta.EntityOp) error {
		name := e.GetClassName()
		if strings.Contains(strings.ToLower(name), "gamerules") {
			rules = e
			current.rules = e
			gt, clockKnown := current.now()
			for _, gRow := range glyphs.observe(e.Get, gt, clockKnown, p.Tick) {
				if err := flushCombat(); err != nil {
					return err
				}
				if err := encode(events, gRow); err != nil {
					return err
				}
				nevents++
				summary["events"] = nevents
			}
		}
		if strings.Contains(name, "PlayerResource") {
			resource = e
		}
		if name == "CDOTA_DataRadiant" {
			if op.Flag(manta.EntityOpDeleted) {
				if dataRadiant == e {
					dataRadiant = nil
				}
			} else {
				dataRadiant = e
			}
			return nil
		}
		if name == "CDOTA_DataDire" {
			if op.Flag(manta.EntityOpDeleted) {
				if dataDire == e {
					dataDire = nil
				}
			} else {
				dataDire = e
			}
			return nil
		}
		if isLaneCreepClass(name) {
			id := fmt.Sprintf("%d:%d", e.GetIndex(), e.GetSerial())
			if op.Flag(manta.EntityOpDeleted) || op.Flag(manta.EntityOpLeft) {
				delete(laneCreeps, id)
			} else {
				laneCreeps[id] = e
			}
			return nil
		}
		if name == "CDOTA_NPC_Observer_Ward" || name == "CDOTA_NPC_Observer_Ward_TrueSight" {
			id := fmt.Sprintf("%d:%d", e.GetIndex(), e.GetSerial())
			gt, clockKnown := current.now()
			if op.Flag(manta.EntityOpDeleted) {
				if row, ok := wards[id]; ok {
					if clockKnown {
						gone := wardDeletedRow(row, gt, e.Get)
						if err := encode(wardOutput, gone); err != nil {
							return err
						}
					}
					delete(wards, id)
				}
				return nil
			}
			if _, known := wards[id]; !known {
				x, y, ok := pos(e)
				if ok {
					kind := "observer"
					if strings.HasSuffix(name, "TrueSight") {
						kind = "sentry"
					}
					row := Row{"entity_id": id, "team": numeric(e.Get("m_iTeamNum")), "x": x, "y": y, "kind": kind, "event": "present", "t": nil}
					if clockKnown {
						row["t"] = gt
						row["event"] = "created"
						if err := encode(wardOutput, row); err != nil {
							return err
						}
					}
					wards[id] = row
				}
			}
			return nil
		}
		if strings.HasPrefix(name, "CDOTA_Unit_Hero_") {
			id := fmt.Sprintf("%d:%d", e.GetIndex(), e.GetSerial())
			if op.Flag(manta.EntityOpDeleted) || op.Flag(manta.EntityOpLeft) {
				delete(heroes, id)
			} else {
				heroes[id] = e
			}
		}
		return nil
	})
	p.Callbacks.OnCDemoPacket(func(_ *dota.CDemoPacket) error {
		if p.Tick < next {
			return nil
		}
		next = p.Tick + uint32(math.Max(1, math.Floor(0.25/interval)))
		gt, curTime, ok := current.nowWithCurTime()
		if !ok {
			return nil
		}
		for _, ward := range wards {
			if ward["t"] == nil {
				ward["t"] = gt
				if err := encode(wardOutput, ward); err != nil {
					return err
				}
			}
		}
		selected := map[string]int{}
		if resource != nil {
			for i := 0; i < 24; i++ {
				h, ok := resource.GetUint32(fmt.Sprintf("m_vecPlayerTeamData.%04d.m_hSelectedHero", i))
				if ok && h != 16777215 {
					if e := p.FindEntityByHandle(uint64(h)); e != nil {
						selected[fmt.Sprintf("%d:%d", e.GetIndex(), e.GetSerial())] = i
					}
				}
			}
		}
		resGet := entityGetter(resource)
		radGet := entityGetter(dataRadiant)
		direGet := entityGetter(dataDire)
		for id, e := range heroes {
			player, selectedHero := selected[id]
			kind := classify(selectedHero, len(selected) > 0, e.Get("m_bIsClone"))
			if kind != "real_hero" {
				continue
			}
			x, y, ok := pos(e)
			if !ok {
				continue
			}
			var vr, vd interface{}
			if mask, ok := asInt(e.Get("m_iTaggedAsVisibleByTeam")); ok {
				vr = mask&(1<<2) != 0
				vd = mask&(1<<3) != 0
			}
			teamNum, hasTeam := asInt(e.Get("m_iTeamNum"))
			var dataGet func(string) interface{}
			if hasTeam {
				if teamNum == 2 {
					dataGet = radGet
				} else if teamNum == 3 {
					dataGet = direGet
				}
			}
			xp, relGold, unrelGold, bbCD, facet := heroV5Fields(e.Get, resGet, dataGet, player, teamNum, curTime, true)
			var pausedVal interface{}
			if rules != nil {
				pausedVal = rules.Get("m_pGameRules.m_bGamePaused")
			}
			state := Row{
				"t":               gt,
				"tick":            p.Tick,
				"server_tick":     tick,
				"entity_id":       id,
				"hero":            snake(strings.TrimPrefix(e.GetClassName(), "CDOTA_Unit_Hero_")),
				"player_index":    player,
				"entity_kind":     kind,
				"team":            numeric(e.Get("m_iTeamNum")),
				"x":               x,
				"y":               y,
				"hp":              numeric(e.Get("m_iHealth")),
				"max_hp":          numeric(e.Get("m_iMaxHealth")),
				"mana":            numeric(e.Get("m_flMana")),
				"max_mana":        numeric(e.Get("m_flMaxMana")),
				"level":           numeric(e.Get("m_iCurrentLevel")),
				"xp":              xp,
				"reliable_gold":   relGold,
				"unreliable_gold": unrelGold,
				"buyback_cd":      bbCD,
				"facet":           facet,
				"life_state":      numeric(e.Get("m_lifeState")),
				"unit_state":      fmt.Sprint(e.Get("m_nUnitState64")),
				"controls":        controlStates(e.Get("m_nUnitState64")),
				"visible_radiant": vr,
				"visible_dire":    vd,
				"abilities":       handles(p, e, "m_vecAbilities", 32),
				"items":           handles(p, e, "m_hItems", 18),
				"paused":          pausedVal,
			}
			if err := encode(states, state); err != nil {
				return err
			}
			samples++
		}
		summary["states"] = samples
		if waveOutput != nil && waves.shouldSample(gt) {
			waveRows := buildWaveRows(gt, collectAliveLaneCreeps(laneCreeps))
			if len(waveRows) > 0 {
				for _, wr := range waveRows {
					if err := encode(waveOutput, wr); err != nil {
						return err
					}
					nwaves++
				}
				waves.markSampled(gt)
				summary["waves"] = nwaves
			}
		}
		return nil
	})
	p.Callbacks.OnCDOTAUserMsg_RadarAlert(func(m *dota.CDOTAUserMsg_RadarAlert) error {
		gt, ok := current.now()
		if !ok {
			return nil
		}
		if err := flushCombat(); err != nil {
			return err
		}
		row := radarAlertRow(m, gt, p.Tick, entityGetter(resource))
		if err := encode(events, row); err != nil {
			return err
		}
		nevents++
		summary["events"] = nevents
		return nil
	})
	p.Callbacks.OnCDOTAUserMsg_SpectatorPlayerUnitOrders(func(m *dota.CDOTAUserMsg_SpectatorPlayerUnitOrders) error {
		if m.GetOrderType() != int32(dota.DotaunitorderT_DOTA_UNIT_ORDER_RADAR) {
			return nil
		}
		gt, ok := current.now()
		if !ok {
			return nil
		}
		if err := flushCombat(); err != nil {
			return err
		}
		var teamVal, playerVal interface{}
		if ent := p.FindEntity(m.GetEntindex()); ent != nil {
			teamVal = ent.Get("m_iTeamNum")
			playerVal = ent.Get("m_nPlayerID")
		}
		row := radarOrderRow(m, gt, p.Tick, teamVal, playerVal, entityGetter(resource))
		if err := encode(events, row); err != nil {
			return err
		}
		nevents++
		summary["events"] = nevents
		return nil
	})
	// Combat timestamps can precede availability of game start time. Retain
	// those facts until the existing clock formula can produce negative times.
	p.Callbacks.OnCDemoPacket(func(_ *dota.CDemoPacket) error { return flushCombat() })
	p.Callbacks.OnCMsgDOTACombatLogEntry(func(m *dota.CMsgDOTACombatLogEntry) error {
		if !keepCombatEntry(m, lookupCombatName) || m.Timestamp == nil {
			return nil
		}
		pending = append(pending, pendingCombat{m, p.Tick})
		return flushCombat()
	})

	return &summary
}

// Keep hero observations and a bounded set of economy/objective facts.
func keepCombatEntry(m *dota.CMsgDOTACombatLogEntry, lookup func(uint32) string) bool {
	if m.GetIsAttackerHero() || m.GetIsTargetHero() {
		return true
	}
	switch m.GetType() {
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_DEATH:
		if lookup != nil && m.TargetName != nil {
			target := lookup(m.GetTargetName())
			switch target {
			case "npc_dota_roshan", "npc_dota_miniboss", "npc_dota_courier":
				return true
			}
			if isMidwayTrackedNonHeroUnit(target) {
				return true
			}
		}
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GAME_STATE:
		if m.GetValue() == 5 {
			return true
		}
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_BUYBACK:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_PURCHASE:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_GOLD:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_XP:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_PLAYERSTATS:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_TEAM_BUILDING_KILL:
		return true
	case dota.DOTA_COMBATLOG_TYPES_DOTA_COMBATLOG_FIRST_BLOOD:
		return true
	}
	return false
}

func combatRow(m *dota.CMsgDOTACombatLogEntry, tick uint32, start float64, lookup func(uint32) string) Row {
	r := Row{"t": float64(m.GetTimestamp()) - start, "tick": tick, "type": m.GetType().String(), "attacker": lookup(m.GetAttackerName()), "target": lookup(m.GetTargetName()), "inflictor": lookup(m.GetInflictorName()), "value": m.GetValue(), "value_name": lookup(m.GetValue()), "damage_type": m.DamageType, "last_hits": m.LastHits, "networth": m.Networth, "gpm": m.Gpm, "xpm": m.Xpm, "gold_reason": m.GoldReason, "xp_reason": m.XpReason, "building_type": m.BuildingType, "is_target_building": m.IsTargetBuilding, "health": m.GetHealth(), "attacker_illusion": m.GetIsAttackerIllusion(), "target_illusion": m.GetIsTargetIllusion(), "target_hero": m.GetIsTargetHero(), "attacker_hero": m.GetIsAttackerHero(), "visibility_scope": "combat_event", "attacker_team": m.GetAttackerTeam(), "target_team": m.GetTargetTeam(), "visible_radiant": m.IsVisibleRadiant, "visible_dire": m.IsVisibleDire, "stun_duration": m.StunDuration, "silence": m.SilenceModifier, "root": m.RootModifier, "location_x": m.LocationX, "location_y": m.LocationY}
	return r
}
