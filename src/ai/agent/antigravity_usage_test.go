package agent

import (
	"math"
	"testing"
)

func TestParseAntigravityUsageGroups(t *testing.T) {
	data := []byte(`{
		"status": "SUCCESS",
		"command": {"name":"usage","data":{"groups":[
			{"name":"Gemini Models","buckets":[
				{"window":"weekly","remaining_fraction":0.92,"reset_time":"2099-12-08T07:38:17Z"},
				{"window":"5h","remaining_fraction":0.98}
			]},
			{"name":"Claude and GPT models","buckets":[
				{"window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}
			]},
			{"name":"Partial","buckets":[
				{"window":"5h","remaining_fraction":0},
				{"window":"weekly","remaining_fraction":null}
			]}
		]}}
	}`)
	groups, err := parseAntigravityUsage(data)
	if err != nil || len(groups) != 3 {
		t.Fatalf("groups = %#v, err = %v", groups, err)
	}
	if g := groups[0]; g.Name != "Gemini Models" || g.Windows[0].Label != "5h" ||
		math.Abs(g.Windows[0].UsedPercent-2) > 1e-9 || math.Abs(g.Windows[1].LeftPercent-92) > 1e-9 ||
		g.Windows[1].ResetAt != "2099-12-08 15:38:17" || g.Windows[1].ResetIn == "" {
		t.Fatalf("Gemini groups misread: %+v", g)
	}
	if g := groups[1]; g.Windows[0].Available || !g.Windows[1].Available ||
		g.Windows[1].LeftPercent != 100 || g.Windows[1].ResetAt != "" || g.Windows[1].ResetIn != "" {
		t.Fatalf("missing window or epoch reset misread: %+v", g)
	}
	if g := groups[2]; !g.Windows[0].Available || g.Windows[0].LeftPercent != 0 ||
		g.Windows[0].UsedPercent != 100 || g.Windows[1].Available {
		t.Fatalf("zero quota and missing quota were conflated: %+v", g)
	}
}

func TestParseAntigravityUsageRejectsWrongEnvelope(t *testing.T) {
	for _, output := range []string{
		`invalid`, `{"status":"ERROR"}`, `{"status":"SUCCESS","command":{"name":"models","data":{"groups":[]}}}`,
		`{"status":"SUCCESS","command":{"name":"usage","data":null}}`,
	} {
		if _, err := parseAntigravityUsage([]byte(output)); err == nil {
			t.Errorf("accepted %s", output)
		}
	}
}
