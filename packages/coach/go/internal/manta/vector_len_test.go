package manta

import "testing"

func buildAffixManagerTestClass() *class {
	socketSer := &serializer{
		name: "CDOTA_DarkCarnival_SocketState",
		fields: []*field{
			{varName: "m_hAffix", model: fieldModelSimple},
		},
	}
	itemSer := &serializer{
		name: "CDOTA_DarkCarnival_ItemState",
		fields: []*field{
			{varName: "m_hItem", model: fieldModelSimple},
			{varName: "m_vecSocketState", model: fieldModelVariableTable, serializer: socketSer},
		},
	}
	mgrSer := &serializer{
		name: "CDOTA_DarkCarnival_AffixManager",
		fields: []*field{
			{varName: "m_vecItemState", model: fieldModelVariableTable, serializer: itemSer},
		},
	}
	return &class{
		classId:    1,
		name:       "CDOTA_DarkCarnival_AffixManager",
		serializer: mgrSer,
		fpCache:    make(map[string]*fieldPath),
		fpNoop:     make(map[string]bool),
	}
}

func setPath(t *testing.T, e *Entity, name string, c cell) {
	t.Helper()
	fp := newFieldPath()
	if !e.class.getFieldPathForName(fp, name) {
		t.Fatalf("failed to resolve field path %q", name)
	}
	e.state.set(fp, c)
}

func TestGetVectorLengthAndShrinkClearsObsoleteEntries(t *testing.T) {
	cls := buildAffixManagerTestClass()
	baseline := newFieldState()
	baseline.share()
	e := newEntity(1, 1, cls, baseline)

	// Missing length stays unknown (never invented as 0).
	if n, ok := e.GetVectorLength("m_vecItemState"); ok || n != 0 {
		t.Fatalf("expected unknown length before decode, got (%d, %v)", n, ok)
	}

	// Explicit zero length before elements exist.
	setPath(t, e, "m_vecItemState", uint64Cell(0))
	if n, ok := e.GetVectorLength("m_vecItemState"); !ok || n != 0 {
		t.Fatalf("expected (0, true), got (%d, %v)", n, ok)
	}

	// Grow m_vecItemState to 3 items and populate nested sockets.
	setPath(t, e, "m_vecItemState", uint64Cell(3))
	setPath(t, e, "m_vecItemState.0000.m_hItem", uint32Cell(101))
	setPath(t, e, "m_vecItemState.0000.m_vecSocketState", uint64Cell(3))
	setPath(t, e, "m_vecItemState.0000.m_vecSocketState.0000.m_hAffix", uint32Cell(1001))
	setPath(t, e, "m_vecItemState.0000.m_vecSocketState.0001.m_hAffix", uint32Cell(1002))
	setPath(t, e, "m_vecItemState.0000.m_vecSocketState.0002.m_hAffix", uint32Cell(1003))
	setPath(t, e, "m_vecItemState.0001.m_hItem", uint32Cell(102))
	setPath(t, e, "m_vecItemState.0002.m_hItem", uint32Cell(103))

	if n, ok := e.GetVectorLength("m_vecItemState"); !ok || n != 3 {
		t.Fatalf("expected item len 3, got (%d, %v)", n, ok)
	}
	if n, ok := e.GetVectorLength("m_vecItemState.0000.m_vecSocketState"); !ok || n != 3 {
		t.Fatalf("expected socket len 3, got (%d, %v)", n, ok)
	}

	// Shrink nested m_vecSocketState from 3 -> 1; slots 1 and 2 must disappear.
	setPath(t, e, "m_vecItemState.0000.m_vecSocketState", uint64Cell(1))
	if n, ok := e.GetVectorLength("m_vecItemState.0000.m_vecSocketState"); !ok || n != 1 {
		t.Fatalf("expected shrunk socket len 1, got (%d, %v)", n, ok)
	}
	if h, ok := e.GetUint32("m_vecItemState.0000.m_vecSocketState.0000.m_hAffix"); !ok || h != 1001 {
		t.Fatalf("slot 0 lost after shrink: (%d, %v)", h, ok)
	}
	if _, ok := e.GetUint32("m_vecItemState.0000.m_vecSocketState.0001.m_hAffix"); ok {
		t.Fatal("stale socket slot 1 survived shrink")
	}
	if _, ok := e.GetUint32("m_vecItemState.0000.m_vecSocketState.0002.m_hAffix"); ok {
		t.Fatal("stale socket slot 2 survived shrink")
	}

	// Shrink outer m_vecItemState from 3 -> 1; items 1 and 2 must disappear.
	setPath(t, e, "m_vecItemState", uint64Cell(1))
	if n, ok := e.GetVectorLength("m_vecItemState"); !ok || n != 1 {
		t.Fatalf("expected shrunk item len 1, got (%d, %v)", n, ok)
	}
	if _, ok := e.GetUint32("m_vecItemState.0001.m_hItem"); ok {
		t.Fatal("stale item slot 1 survived shrink")
	}
	if _, ok := e.GetUint32("m_vecItemState.0002.m_hItem"); ok {
		t.Fatal("stale item slot 2 survived shrink")
	}
	m := e.Map()
	if _, stale := m["m_vecItemState.0002.m_hItem"]; stale {
		t.Fatalf("Map() leaked stale item slot: %v", m)
	}
}

func TestGetVectorLengthBaselineCopyOnWrite(t *testing.T) {
	cls := buildAffixManagerTestClass()
	baseline := newFieldState()
	eBase := &Entity{class: cls, state: baseline}
	setPath(t, eBase, "m_vecItemState", uint64Cell(2))
	setPath(t, eBase, "m_vecItemState.0000.m_hItem", uint32Cell(201))
	setPath(t, eBase, "m_vecItemState.0001.m_hItem", uint32Cell(202))
	baseline.share()

	e1 := newEntity(1, 1, cls, baseline)
	e2 := newEntity(2, 1, cls, baseline)

	// Shrinking e1 must NOT mutate e2 or baseline.
	setPath(t, e1, "m_vecItemState", uint64Cell(1))
	if n, ok := e1.GetVectorLength("m_vecItemState"); !ok || n != 1 {
		t.Fatalf("e1 len want 1, got (%d, %v)", n, ok)
	}
	if n, ok := e2.GetVectorLength("m_vecItemState"); !ok || n != 2 {
		t.Fatalf("e2 len mutated by e1 shrink: got (%d, %v)", n, ok)
	}
	if h, ok := e2.GetUint32("m_vecItemState.0001.m_hItem"); !ok || h != 202 {
		t.Fatalf("e2 slot 1 mutated by e1 shrink: got (%d, %v)", h, ok)
	}
}
