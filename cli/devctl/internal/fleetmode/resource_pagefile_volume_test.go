package fleetmode

import "testing"

func TestPagefileVolumeAssociationNeverOpensPagefileAndRejectsRaces(t *testing.T) {
	guid := `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`
	other := `\\?\Volume{aaaaaaaa-89ab-cdef-0123-456789abcdef}\`
	path := `C:\pagefile.sys`
	for _, scenario := range []string{"valid_zero", "remote", "open_failed", "counter_failed", "remapped", "held_changed", "root_replaced", "root_missing"} {
		t.Run(scenario, func(t *testing.T) {
			held := &fixtureVolumeHandle{guid: guid, identity: "volume-root"}
			named := held
			mapped := guid
			if scenario == "remote" {
				mapped = ""
			}
			opens, counters := 0, 0
			ops := resourceVolumeOps{
				localVolume: func(got string) string {
					if got != path {
						t.Fatal("CIM source path changed")
					}
					return mapped
				},
				open: func(got string) (resourceVolumeHandle, bool) {
					if got != guid {
						t.Fatal("attempted pagefile or alternate path open")
					}
					opens++
					if scenario == "open_failed" || named == nil {
						return nil, false
					}
					return named, true
				},
				counters: func(got string) (uint64, uint64, uint64, bool) {
					if got != guid {
						t.Fatal("counters not bound to retained root GUID")
					}
					counters++
					switch scenario {
					case "remapped":
						mapped = other
					case "held_changed":
						held.identity = "changed"
					case "root_replaced":
						named = &fixtureVolumeHandle{guid: guid, identity: "successor"}
					case "root_missing":
						named = nil
					}
					return 0, 100, 0, scenario != "counter_failed"
				},
			}
			actual, available, total, free, ok := readAssociatedResourceVolume(path, ops)
			if ok != (scenario == "valid_zero") {
				t.Fatalf("unexpected association result %s: %v", scenario, ok)
			}
			if ok && (actual != guid || available != 0 || free != 0 || total != 100) {
				t.Fatal("genuine zero counters lost")
			}
			if scenario == "remote" && (opens != 0 || counters != 0) {
				t.Fatal("remote volume was accessed")
			}
			if scenario == "open_failed" && counters != 0 {
				t.Fatal("failed root open admitted counters")
			}
			if scenario != "remote" && scenario != "open_failed" && !held.closed {
				t.Fatal("held root leaked")
			}
			if scenario == "root_replaced" && !named.closed {
				t.Fatal("reopened successor root leaked")
			}
		})
	}
}
