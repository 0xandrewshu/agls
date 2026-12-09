package main

import "testing"

func TestFilter(t *testing.T) {
	sessions := []Session{
		{PID: 1, Status: "busy", Model: "model-a", Host: "box"},
		{PID: 2, Status: "idle"},
	}
	for expr, want := range map[string][]int{
		"":                                      {1, 2},
		`.status == "busy"`:                     {1},
		`select(.status == "idle")`:             {2},
		`.host == "box" and .pid < 2`:           {1},
		`(.model // "") | startswith("model-")`: {1},
		`.model`:                                {1}, // absent is null
		`empty`:                                 {},
	} {
		f, err := newFilter(expr)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		got, err := applyFilter(f, sessions)
		if err != nil || len(got) != len(want) {
			t.Errorf("%s: got %+v, %v; want PIDs %v", expr, got, err, want)
			continue
		}
		for i := range got {
			if got[i].PID != want[i] {
				t.Errorf("%s: got PID %d, want %d", expr, got[i].PID, want[i])
			}
		}
	}
	for _, bad := range []string{`.status ==`, `nosuchfunction`} {
		if _, err := newFilter(bad); err == nil {
			t.Errorf("%s compiled", bad)
		}
	}
	f, err := newFilter(`.model | startswith("m")`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyFilter(f, sessions); err == nil {
		t.Error("an error on a missing field was swallowed")
	}
}
