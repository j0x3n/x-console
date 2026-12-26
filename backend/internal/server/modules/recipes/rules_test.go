package recipes

import (
	"encoding/json"
	"os"
	"testing"
)

// The frontend runs the same cases (rules.test.ts).
func TestTextRules(t *testing.T) {
	raw, err := os.ReadFile("../../../../../web/src/features/recipes/testdata/rules.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		TakenOut [][]any
		Tips     [][2]string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases.TakenOut {
		text, name, want := c[0].(string), c[1].(string), c[2].(bool)
		if got := onlyTakenOut(text, name); got != want {
			t.Errorf("onlyTakenOut(%q, %q) = %v", text, name, got)
		}
	}
	for _, c := range cases.Tips {
		if got := stripTipsHeading(c[0]); got != c[1] {
			t.Errorf("stripTipsHeading(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestSplitDishHint(t *testing.T) {
	for _, c := range [][3]string{
		{"切末，以上调料按口味增减", "切末", "以上调料按口味增减"},
		{"以上调料按口味增减", "", "以上调料按口味增减"},
		{"切末（以上用量可根据喜好调整）", "切末", "以上用量可根据喜好调整"},
		{"拍碎。备注：所有调料自行调整", "拍碎", "所有调料自行调整"},
		{"切段", "切段", ""},
		{"所有食材切丁", "所有食材切丁", ""},
		{"用量按口味增减", "用量按口味增减", ""},
	} {
		rest, hint := splitDishHint(c[0])
		if rest != c[1] || hint != c[2] {
			t.Errorf("splitDishHint(%q) = %q, %q", c[0], rest, hint)
		}
	}
}

func TestRepairFollowsTheRules(t *testing.T) {
	var a aiRecipe
	if err := json.Unmarshal([]byte(`{"title":"香辣虾","tips":"## 备注\n火要大","nutrition":["low_fat","high_fat","high_sodium"],
"ingredients":[{"name":"虾"},{"name":"花椒"},{"name":"盐","note":"以上调料按口味增减"}],
"steps":[{"text":"花椒爆香后捞出花椒","ingredients":[1]},{"text":"捞出花椒，下虾","ingredients":[0,1]},{"text":"虾炸熟捞出","ingredients":[0]}]}`), &a); err != nil {
		t.Fatal(err)
	}
	d, err := validate(repair(a))
	if err != nil {
		t.Fatal(err)
	}
	// "花椒爆香后捞出花椒" both cooks it and takes it out, so it stays
	want := [][]int{{1}, {0}, {0}}
	for i, s := range d.steps {
		got, _ := json.Marshal(s.Ingredients)
		exp, _ := json.Marshal(want[i])
		if string(got) != string(exp) {
			t.Errorf("step %d ingredients: %s, want %s", i+1, got, exp)
		}
	}
	if note := str(d.ingredients[2].Note); note != "" {
		t.Errorf("note: %q", note)
	}
	if d.tips != "火要大\n\n以上调料按口味增减" {
		t.Errorf("tips: %q", d.tips)
	}
	if got, _ := json.Marshal(d.nutrition); string(got) != `["high_fat","high_sodium"]` {
		t.Errorf("nutrition: %s", got)
	}
}
