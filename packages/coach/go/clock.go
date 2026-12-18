package main

import "dsh-dota-coach/extract/internal/manta"

// One clock for entity observations; combat timestamps already exclude pauses.
type matchClock struct {
	rules          *manta.Entity
	tick           uint32
	interval       float64
	basis          Row
	fallbackStart  float64
	fallbackSource string
}

func newClockBasis() Row {
	return Row{"name": "server_tick_pause_adjusted", "unit": "seconds", "zero": "horn_game_start", "pregame": "negative", "entity_formula": "(server_tick - total_paused_ticks - active_pause_ticks) * tick_interval - game_start_time", "combat_formula": "combat_timestamp - game_start_time", "pause_handling": "completed_and_active_pause_ticks_excluded", "pause_observed": nil, "total_paused_ticks": nil, "game_end": nil}
}
func (c *matchClock) setFallbackStart(start float64, source string) {
	if start > 0 && c.fallbackStart == 0 {
		c.fallbackStart = start
		c.fallbackSource = source
	}
}
func (c *matchClock) startTime() (float64, bool) {
	if c.rules != nil {
		if start, ok := numeric(c.rules.Get("m_pGameRules.m_flGameStartTime")).(float64); ok && start > 0 {
			return start, true
		}
	}
	if c.fallbackStart > 0 {
		return c.fallbackStart, true
	}
	return 0, false
}
func (c *matchClock) now() (float64, bool) {
	if c.rules != nil {
		if n, ok := asInt(c.rules.Get("m_pGameRules.m_nTotalPausedTicks")); ok {
			c.basis["total_paused_ticks"] = n
			if n > 0 {
				c.basis["pause_observed"] = true
			}
		}
		if paused, ok := c.rules.Get("m_pGameRules.m_bGamePaused").(bool); ok {
			if c.basis["pause_observed"] != true {
				c.basis["pause_observed"] = paused
			}
		}
		c.basis["tick_interval"] = c.interval
		c.basis["game_start_time"] = numeric(c.rules.Get("m_pGameRules.m_flGameStartTime"))
	}
	if gt, ok := gameClock(c.tick, c.interval, c.rules); ok {
		return gt, true
	}
	if c.fallbackStart > 0 && c.tick > 0 && c.interval > 0 {
		var paused int64
		var isPaused bool
		var pauseStart int64
		if c.rules != nil {
			paused, _ = asInt(c.rules.Get("m_pGameRules.m_nTotalPausedTicks"))
			isPaused, _ = c.rules.Get("m_pGameRules.m_bGamePaused").(bool)
			pauseStart, _ = asInt(c.rules.Get("m_pGameRules.m_nPauseStartTick"))
		}
		if c.basis["game_start_time"] == nil || c.basis["game_start_time"] == float64(0) {
			c.basis["game_start_time"] = c.fallbackStart
			c.basis["zero"] = c.fallbackSource
		}
		return clockFromTicks(c.tick, c.interval, c.fallbackStart, paused, isPaused, pauseStart)
	}
	return 0, false
}
func (c *matchClock) nowWithCurTime() (float64, float64, bool) {
	gt, ok := c.now()
	if !ok {
		return 0, 0, false
	}
	start, ok := c.startTime()
	if !ok || start <= 0 {
		return 0, 0, false
	}
	return gt, gt + start, true
}
func (c *matchClock) observeEnd(row Row) {
	if row["type"] != "DOTA_COMBATLOG_TEAM_BUILDING_KILL" {
		return
	}
	target := row["target"]
	if target == "npc_dota_goodguys_fort" || target == "npc_dota_badguys_fort" {
		c.basis["game_end"] = Row{"t": row["t"], "source": "DOTA_COMBATLOG_TEAM_BUILDING_KILL", "target": target}
	}
}

func objectiveRow(now func() (float64, bool), kind, building, id string) Row {
	row := Row{"what": kind, "building_id": building, "entity_id": id, "t": nil}
	if t, known := now(); known {
		row["t"] = t
	}
	return row
}

func objectiveRowWithDetails(now func() (float64, bool), kind, building, id string, x, y float64, hasPos bool, maxHP interface{}) Row {
	row := objectiveRow(now, kind, building, id)
	if hasPos && isFinite(x) && isFinite(y) {
		row["x"] = x
		row["y"] = y
	} else {
		row["x"] = nil
		row["y"] = nil
	}
	row["max_hp"] = numeric(maxHP)
	return row
}
