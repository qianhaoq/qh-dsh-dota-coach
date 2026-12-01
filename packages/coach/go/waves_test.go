package main

import (
	"encoding/json"
	"math"
	"testing"
)

func TestIsLaneCreepClass(t *testing.T) {
	if !isLaneCreepClass("CDOTA_BaseNPC_Creep_Lane") {
		t.Fatal("expected lane creep class to match")
	}
	if !isLaneCreepClass("CDOTA_BaseNPC_Creep_Siege") {
		t.Fatal("expected siege creep class to match")
	}
	for _, other := range []string{"CDOTA_BaseNPC_Creep_Neutral", "CDOTA_BaseNPC_Creep", "CDOTA_Unit_Hero_Axe", ""} {
		if isLaneCreepClass(other) {
			t.Fatalf("unexpected lane creep match for %q", other)
		}
	}
}

func TestClassifyLaneCorridor(t *testing.T) {
	cases := []struct {
		name string
		x, y float64
		want string
	}{
		// Top lane (left/top outer corridor)
		{"radiant_top_rax", -6400, -3400, "top"},
		{"radiant_top_t2", -6160, -872, "top"},
		{"radiant_top_t1", -6269, 1816, "top"},
		{"top_left_corner", -6600, 6000, "top"},
		{"dire_top_t1", -4736, 6016, "top"},
		{"dire_top_t2", -100, 6016, "top"},
		{"dire_top_t3", 3552, 5776, "top"},
		{"dire_top_rax", 3800, 5750, "top"},
		// Mid lane (diagonal from Radiant bottom-left to Dire top-right)
		{"radiant_ancient", -5800, -5300, "mid"},
		{"radiant_mid_rax", -4700, -4200, "mid"},
		{"radiant_mid_t2", -3500, -2800, "mid"},
		{"radiant_mid_t1", -1500, -1400, "mid"},
		{"mid_river", 0, 0, "mid"},
		{"dire_mid_t1", 500, 650, "mid"},
		{"dire_mid_t2", 2500, 2100, "mid"},
		{"dire_mid_t3", 4200, 3700, "mid"},
		{"dire_ancient", 5500, 5000, "mid"},
		// Bot lane (bottom/right outer corridor)
		{"radiant_bot_rax", -4200, -6050, "bot"},
		{"radiant_bot_t3", -3952, -6112, "bot"},
		{"radiant_bot_t2", -100, -6100, "bot"},
		{"radiant_bot_t1", 4900, -6100, "bot"},
		{"bot_right_corner", 6600, -6000, "bot"},
		{"dire_bot_t1", 6200, -1700, "bot"},
		{"dire_bot_t2", 6250, 900, "bot"},
		{"dire_bot_t3", 6272, 3032, "bot"},
		{"dire_bot_rax", 6300, 3400, "bot"},
		// Jungles & out-of-world must stay unclassified
		{"radiant_triangle", -3000, -500, ""},
		{"radiant_main_jungle", 1000, -3500, ""},
		{"dire_main_jungle", -1000, 3500, ""},
		{"dire_triangle", 3000, 500, ""},
		{"uninitialized_cell_zero", -16384, -16384, ""},
		{"nan_x", math.NaN(), 0, ""},
		{"inf_y", 0, math.Inf(1), ""},
	}
	for _, tc := range cases {
		if got := classifyLaneCorridor(tc.x, tc.y); got != tc.want {
			t.Errorf("%s (%v, %v): got %q, want %q", tc.name, tc.x, tc.y, got, tc.want)
		}
	}
}

func TestWaveFrontLeadingClusterAndCounts(t *testing.T) {
	// Top lane has two Radiant waves:
	//   - leading wave near Dire top T2 (-600, 6000) & (-400, 6000)
	//   - trailing wave near Radiant top T2 (-6200, -800) & (-6200, -1000)
	// And one Dire wave near Dire top T2 (-100, 6100), (100, 6100) plus a trailing Dire wave at (3500, 5800).
	creeps := []laneCreepSample{
		{team: 2, x: -6200, y: -800},
		{team: 2, x: -6200, y: -1000},
		{team: 2, x: -600, y: 6000},
		{team: 2, x: -400, y: 6000},
		{team: 3, x: 3500, y: 5800},
		{team: 3, x: -100, y: 6100},
		{team: 3, x: 100, y: 6100},
		// Jungle creep must be ignored
		{team: 2, x: 1000, y: -3500},
		// Mid lane: Radiant only, Dire cleared -> Dire must report {count: 0}
		{team: 2, x: 100, y: 100},
		{team: 2, x: 300, y: 300},
	}

	rows := buildWaveRows(600.0, creeps)
	if len(rows) != 3 {
		t.Fatalf("expected 3 lane rows (top, mid, bot), got %d: %v", len(rows), rows)
	}

	byLane := map[string]Row{}
	for _, r := range rows {
		byLane[r["lane"].(string)] = r
	}

	// Top: leading Radiant cluster averages (-500, 6000) with total count 4.
	topRad := byLane["top"]["radiant"].(Row)
	if topRad["x"] != float64(-500) || topRad["y"] != float64(6000) || topRad["count"] != 4 {
		t.Fatalf("unexpected top radiant front: %v", topRad)
	}
	// Top: leading Dire cluster (lowest x+y) averages (0, 6100) with total count 3.
	topDire := byLane["top"]["dire"].(Row)
	if topDire["x"] != float64(0) || topDire["y"] != float64(6100) || topDire["count"] != 3 {
		t.Fatalf("unexpected top dire front: %v", topDire)
	}

	// Mid: Radiant averages (200, 200) count 2; Dire has explicit {count: 0}.
	midRad := byLane["mid"]["radiant"].(Row)
	midDire := byLane["mid"]["dire"].(Row)
	if midRad["x"] != float64(200) || midRad["y"] != float64(200) || midRad["count"] != 2 {
		t.Fatalf("unexpected mid radiant front: %v", midRad)
	}
	if midDire["count"] != 0 || midDire["x"] != nil || midDire["y"] != nil {
		t.Fatalf("expected empty mid dire {count: 0}, got %v", midDire)
	}

	// Bot: both sides empty at t >= 0 -> both explicit {count: 0}.
	botRad := byLane["bot"]["radiant"].(Row)
	botDire := byLane["bot"]["dire"].(Row)
	if botRad["count"] != 0 || botDire["count"] != 0 {
		t.Fatalf("expected empty bot lane {count: 0} for both sides, got rad=%v dire=%v", botRad, botDire)
	}

	// Verify JSON matches dota2.ai Trace v5 build.js schema.
	b, err := json.Marshal(byLane["top"])
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]interface{}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["lane"] != "top" || decoded["t"] != float64(600) {
		t.Fatalf("unexpected serialized wave row: %s", string(b))
	}
}

func TestWavePreHornUnknownHandling(t *testing.T) {
	// Before horn (t < 0) with 0 creeps alive: must emit NO rows (unknown, not {count: 0}).
	if rows := buildWaveRows(-30.0, nil); len(rows) != 0 {
		t.Fatalf("pre-horn with no creeps must emit nothing, got %v", rows)
	}
	// At horn (t == 0) with 0 creeps alive: emits explicit {count: 0} for all 3 lanes.
	rowsAtZero := buildWaveRows(0.0, nil)
	if len(rowsAtZero) != 3 {
		t.Fatalf("expected 3 empty lane rows at t=0, got %v", rowsAtZero)
	}
	for _, r := range rowsAtZero {
		if r["radiant"].(Row)["count"] != 0 || r["dire"].(Row)["count"] != 0 {
			t.Fatalf("expected count 0 at t=0, got %v", r)
		}
	}
	// Pre-horn with Radiant creep only: Dire side must remain nil (unknown), not {count: 0}.
	partial := buildWaveRows(-1.0, []laneCreepSample{{team: 2, x: 0, y: 0}})
	if len(partial) != 1 || partial[0]["lane"] != "mid" || partial[0]["dire"] != nil {
		t.Fatalf("pre-horn partial lane should keep absent side nil, got %v", partial)
	}
}

func TestWaveSampler1HzAndPauseSafe(t *testing.T) {
	s := &waveSampler{}
	if !s.shouldSample(0.03) {
		t.Fatal("first sample should run")
	}
	s.markSampled(0.03)
	for _, gt := range []float64{0.28, 0.53, 0.78, 0.99} {
		if s.shouldSample(gt) {
			t.Fatalf("unexpected sub-second resample at %v", gt)
		}
	}
	if !s.shouldSample(1.02) {
		t.Fatal("expected 1 Hz sample at 1.02s")
	}
	s.markSampled(1.02)
	// Frozen clock during pause must not emit duplicates.
	if s.shouldSample(1.02) || s.shouldSample(1.50) {
		t.Fatal("paused/same second must not resample")
	}
	if !s.shouldSample(2.00) {
		t.Fatal("expected sample when clock advances to next second")
	}
	if s.shouldSample(math.NaN()) || s.shouldSample(math.Inf(1)) {
		t.Fatal("non-finite game time must not sample")
	}
}
