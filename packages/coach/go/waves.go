package main

import (
	"math"

	"dsh-dota-coach/extract/internal/manta"
)

const (
	waveClusterRadius = 1500.0
	waveMaxMapCoord   = 9000.0
)

var waveLanes = []string{"top", "mid", "bot"}

type laneCreepSample struct {
	team int64
	x    float64
	y    float64
}

type waveSampler struct {
	hasLast bool
	lastSec int
}

func (w *waveSampler) shouldSample(gt float64) bool {
	if math.IsNaN(gt) || math.IsInf(gt, 0) {
		return false
	}
	sec := int(math.Floor(gt))
	return !w.hasLast || sec > w.lastSec
}

func (w *waveSampler) markSampled(gt float64) {
	w.hasLast = true
	w.lastSec = int(math.Floor(gt))
}

func isLaneCreepClass(name string) bool {
	return name == "CDOTA_BaseNPC_Creep_Lane" || name == "CDOTA_BaseNPC_Creep_Siege"
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

// classifyLaneCorridor maps a world coordinate (x, y) to "top", "mid", "bot",
// or "" if outside the lane corridors (jungle or out-of-world).
// Dota 2 map geometry:
//   - Radiant base bottom-left (~(-7000,-7000)), Dire base top-right (~(+7000,+7000)).
//   - Mid runs along the y ≈ x diagonal.
//   - Top runs along the left/top outer border (y - x > 0, x < -4400 or y > 4400).
//   - Bot runs along the bottom/right outer border (y - x < 0, x > 4400 or y < -4400).
//
// Side-lane edges are checked before mid when |y - x| >= 1600 so Dire top
// barracks (~(+3800,+5750)) and Radiant bot barracks (~(-4200,-6050)) remain
// classified in their side lanes rather than mid.
func classifyLaneCorridor(x, y float64) string {
	if !isFinite(x) || !isFinite(y) {
		return ""
	}
	if math.Abs(x) > waveMaxMapCoord || math.Abs(y) > waveMaxMapCoord {
		return ""
	}
	d := y - x
	if d >= 1600 && (x < -4400 || y > 4400) {
		return "top"
	}
	if d <= -1600 && (x > 4400 || y < -4400) {
		return "bot"
	}
	if math.Abs(d) < 2200 {
		return "mid"
	}
	return ""
}

func waveProgress(x, y float64, team int64) float64 {
	if team == 3 {
		return -(x + y)
	}
	return x + y
}

// waveSideFront computes the leading wave front for one side in one lane.
//   - When creeps are alive: returns {x, y, count} where (x, y) is the average
//     position of the forward-most wave cluster (within waveClusterRadius of the
//     most advanced creep) and count is the total alive creeps on that side in
//     that lane.
//   - When 0 creeps are alive and gt >= 0: returns {count: 0}.
//   - When 0 creeps are alive and gt < 0 (pre-horn): returns nil (unknown).
func waveSideFront(creeps []laneCreepSample, team int64, gt float64) interface{} {
	if len(creeps) == 0 {
		if gt >= 0 {
			return Row{"count": 0}
		}
		return nil
	}
	lead := creeps[0]
	bestProg := waveProgress(lead.x, lead.y, team)
	for _, c := range creeps[1:] {
		prog := waveProgress(c.x, c.y, team)
		if prog > bestProg || (prog == bestProg && (c.x < lead.x || (c.x == lead.x && c.y < lead.y))) {
			lead = c
			bestProg = prog
		}
	}
	var sumX, sumY float64
	clusterCount := 0
	for _, c := range creeps {
		if math.Hypot(c.x-lead.x, c.y-lead.y) <= waveClusterRadius {
			sumX += c.x
			sumY += c.y
			clusterCount++
		}
	}
	return Row{
		"x":     math.Round(sumX / float64(clusterCount)),
		"y":     math.Round(sumY / float64(clusterCount)),
		"count": len(creeps),
	}
}

// buildWaveRows produces Trace v5 waves.jsonl rows for all lanes at game time gt.
// Before the horn (gt < 0), lanes with no alive creeps on either side are omitted
// so pre-horn absence stays unknown rather than asserting empty waves.
func buildWaveRows(gt float64, creeps []laneCreepSample) []Row {
	if !isFinite(gt) {
		return nil
	}
	grouped := map[string]map[int64][]laneCreepSample{
		"top": {2: nil, 3: nil},
		"mid": {2: nil, 3: nil},
		"bot": {2: nil, 3: nil},
	}
	for _, c := range creeps {
		if c.team != 2 && c.team != 3 {
			continue
		}
		lane := classifyLaneCorridor(c.x, c.y)
		if lane == "" {
			continue
		}
		grouped[lane][c.team] = append(grouped[lane][c.team], c)
	}
	rows := make([]Row, 0, len(waveLanes))
	for _, lane := range waveLanes {
		rad := waveSideFront(grouped[lane][2], 2, gt)
		dire := waveSideFront(grouped[lane][3], 3, gt)
		if rad == nil && dire == nil {
			continue
		}
		rows = append(rows, Row{
			"t":       gt,
			"lane":    lane,
			"radiant": rad,
			"dire":    dire,
		})
	}
	return rows
}

func collectAliveLaneCreeps(entities map[string]*manta.Entity) []laneCreepSample {
	if len(entities) == 0 {
		return nil
	}
	out := make([]laneCreepSample, 0, len(entities))
	for _, e := range entities {
		life, ok := asInt(e.Get("m_lifeState"))
		if !ok || life != 0 {
			continue
		}
		team, ok := asInt(e.Get("m_iTeamNum"))
		if !ok || (team != 2 && team != 3) {
			continue
		}
		x, y, ok := pos(e)
		if !ok || !isFinite(x) || !isFinite(y) {
			continue
		}
		out = append(out, laneCreepSample{team: team, x: x, y: y})
	}
	return out
}
