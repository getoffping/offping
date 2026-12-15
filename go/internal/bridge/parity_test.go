// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
)

// parity.json holds bridge.py's own answers (go/testdata/make_parity.py); Go must match them exactly.
type parityCases struct {
	Clean   [][2]string `json:"clean"`
	Shorten [][3]any    `json:"shorten"`
	Split   [][4]any    `json:"split"`
	Route   [][3]any    `json:"route"`
	Tagged  [][2]any    `json:"tagged"`
	Words   [][2]any    `json:"words"`
}

func loadParity(t *testing.T) parityCases {
	t.Helper()
	data, err := os.ReadFile("../../testdata/parity.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases parityCases
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func strs(v any) []string {
	if v == nil {
		return nil
	}
	var out []string
	for _, s := range v.([]any) {
		out = append(out, s.(string))
	}
	return out
}

func TestParityWithPython(t *testing.T) {
	cases := loadParity(t)
	for i, c := range cases.Clean {
		if got := GSMClean(c[0]); got != c[1] {
			t.Errorf("clean #%d %q: got %q, want %q", i, c[0], got, c[1])
		}
	}
	for i, c := range cases.Shorten {
		if got := Shorten(c[0].(string), int(c[1].(float64))); got != c[2] {
			t.Errorf("shorten #%d: got %q, want %q", i, got, c[2])
		}
	}
	for i, c := range cases.Split {
		got, err := SplitParts(c[0].(string), int(c[1].(float64)), c[2].(string))
		want := strs(c[3])
		if c[3] == nil {
			if err == nil {
				t.Errorf("split #%d: want an error, got %q", i, got)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("split #%d size %v tag %q: got %q (%v), want %q", i, c[1], c[2], got, err, want)
		}
	}
	for i, c := range cases.Route {
		trigger, question := Route(c[0].(string), c[1].(string))
		want := c[2].([]any)
		wantTrigger, _ := want[0].(string)
		wantQuestion, _ := want[1].(string)
		if trigger != wantTrigger || question != wantQuestion {
			t.Errorf("route #%d %q pin %q: got (%q, %q), want %v", i, c[0], c[1], trigger, question, want)
		}
	}
	for i, c := range cases.Tagged {
		tag, rest := TaggedQuestion(c[0].(string))
		want := c[1].([]any)
		wantTag, _ := want[0].(string)
		if tag != wantTag || rest != want[1].(string) {
			t.Errorf("tagged #%d %q: got (%q, %q), want %v", i, c[0], tag, rest, want)
		}
	}
	for i, c := range cases.Words {
		var got []string
		for w := range words(c[0].(string)) {
			got = append(got, w)
		}
		sort.Strings(got)
		if want := strs(c[1]); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("words #%d %q: got %q, want %q", i, c[0], got, want)
		}
	}
	t.Logf("checked %d clean, %d shorten, %d split, %d route, %d tag cases", len(cases.Clean),
		len(cases.Shorten), len(cases.Split), len(cases.Route), len(cases.Tagged))
}
