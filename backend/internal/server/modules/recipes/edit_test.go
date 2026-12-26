package recipes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/j0x3n/x-console/backend/internal/server/modules/recipes/api"
)

// editCases is web/src/features/recipes/testdata/edits.json; the frontend diff
// applies the same inputs.
type editCases struct {
	Recipe map[string]any `json:"recipe"`
	Cases  []struct {
		Name  string         `json:"name"`
		Input map[string]any `json:"input"`
		Error string         `json:"error"`
		Want  map[string]any `json:"want"`
	} `json:"cases"`
}

func loadEditCases(t *testing.T) editCases {
	t.Helper()
	raw, err := os.ReadFile("../../../../../web/src/features/recipes/testdata/edits.json")
	if err != nil {
		t.Fatal(err)
	}
	var out editCases
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *rig) run(name string, input any) (string, error) {
	raw, _ := json.Marshal(input)
	out, err := r.env.App.Deps.Actions.Run(context.Background(), name, raw)
	res, _ := json.Marshal(out)
	return string(res), err
}

// shape is the part of a recipe the cases compare, in the form of the file.
func shape(v api.Recipe) map[string]any {
	ings := []any{}
	for _, in := range v.Ingredients {
		ings = append(ings, strings.TrimSpace(in.Name+" "+*in.Amount))
	}
	steps := []any{}
	for _, s := range v.Steps {
		timers := []any{}
		for _, tm := range *s.Timers {
			timers = append(timers, []any{tm.Label, tm.Seconds})
		}
		steps = append(steps, []any{*s.Title, s.Text, timers, *s.Ingredients})
	}
	raw, _ := json.Marshal(map[string]any{"ingredients": ings, "steps": steps})
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out
}

func TestUpdateActionCases(t *testing.T) {
	r := setup(t)
	cases := loadEditCases(t)
	for _, c := range cases.Cases {
		t.Run(c.Name, func(t *testing.T) {
			before := r.create(t, cases.Recipe)
			c.Input["id"] = before.Id
			_, err := r.run("recipes.update", c.Input)
			after := r.getRecipe(t, before.Id)
			if c.Error != "" {
				if err == nil || !strings.Contains(err.Error(), c.Error) {
					t.Fatalf("want error %q, got %v", c.Error, err)
				}
				if !reflect.DeepEqual(shape(after), shape(before)) {
					t.Fatalf("a refused edit changed the recipe: %v", shape(after))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := shape(after)
			for key, want := range c.Want {
				if !reflect.DeepEqual(got[key], want) {
					t.Errorf("%s:\n got %v\nwant %v", key, got[key], want)
				}
			}
		})
	}
}

func TestUpdateActionKeepsTheRecipe(t *testing.T) {
	r := setup(t)
	cases := loadEditCases(t)
	before := r.create(t, cases.Recipe)
	r.env.MustDo(http.MethodPost, "/meals", map[string]any{"slot": "dinner", "recipeId": before.Id, "cooked": true, "rating": 4}, nil)
	sub, cancel := r.env.App.Deps.Bus.Subscribe("recipe.updated", 8)
	defer cancel()

	out, err := r.run("recipes.update", map[string]any{"id": before.Id, "stepEdits": cases.Cases[0].Input["stepEdits"]})
	if err != nil || !strings.Contains(out, `"changes":["修改原第 3 步：正文、计时"]`) {
		t.Fatalf("update: %s %v", out, err)
	}
	after := r.getRecipe(t, before.Id)
	if after.CookedCount != 1 || after.AvgRating == nil || *after.AvgRating != 4 || after.Title != "干锅香辣虾" {
		t.Fatalf("meals: %+v", after)
	}
	if n := len(r.list(t, "").Items); n != 1 {
		t.Fatalf("recipes: %d", n)
	}
	select {
	case ev := <-sub:
		if ev.Topic != "recipe.updated" {
			t.Fatal(ev.Topic)
		}
	default:
		t.Fatal("no recipe.updated")
	}
	var audited int
	if err := r.env.App.Deps.DB.QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'recipe.update'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatalf("audit: %d %v", audited, err)
	}

	out, err = r.run("recipes.update", map[string]any{"id": before.Id, "title": "香辣虾",
		"ingredients": []map[string]any{{"name": "虾", "amount": "600 克"}, {"name": "土豆", "amount": "2 个"}, {"name": "蒜"}}})
	for _, want := range []string{"菜名：干锅香辣虾 改为 香辣虾", "新增食材：蒜", "删除食材：干辣椒、花椒、盐", "修改食材：虾"} {
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("summary without %q: %s %v", want, out, err)
		}
	}

	// the recipe was deleted before the user approved the change
	r.env.MustDo(http.MethodDelete, "/recipes/"+idStr(before.Id), nil, nil)
	for _, id := range []int64{before.Id, 999} {
		_, err = r.run("recipes.update", map[string]any{"id": id, "title": "a"})
		if err == nil || !strings.Contains(err.Error(), "菜谱不存在") {
			t.Fatalf("missing recipe: %v", err)
		}
	}
}

func TestCreateActionRefusesASecondCopy(t *testing.T) {
	r := setup(t)
	first := r.create(t, map[string]any{"title": "干锅香辣虾"})
	_, err := r.run("recipes.create", map[string]any{"title": " 干锅 香辣虾 "})
	if err == nil || !strings.Contains(err.Error(), "id 是 "+idStr(first.Id)) || !strings.Contains(err.Error(), "recipes.update") {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := r.run("recipes.create", map[string]any{"title": "干锅香辣虾", "allowDuplicate": true}); err != nil {
		t.Fatal(err)
	}
	// the page may still make a second one
	r.create(t, map[string]any{"title": "干锅香辣虾"})
	if n := len(r.list(t, "").Items); n != 3 {
		t.Fatalf("recipes: %d", n)
	}
}
