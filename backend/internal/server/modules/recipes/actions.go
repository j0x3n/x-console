package recipes

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"strconv"

	"github.com/j0x3n/x-console/backend/internal/server/actions"
	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/modules/recipes/api"
	"github.com/j0x3n/x-console/backend/internal/server/modules/recipes/db"
)

const stepProperties = `"title":{"type":"string"},"text":{"type":"string"},
"timers":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"seconds":{"type":"integer"},"maxSeconds":{"type":"integer"}},"required":["label","seconds"],"additionalProperties":false}},
"ingredients":{"type":"array","items":{"type":"integer"}}`

const recipeProperties = `"title":{"type":"string"},"summary":{"type":"string"},"servings":{"type":"string"},"totalMinutes":{"type":"integer","minimum":1,"maximum":10080},
"ingredients":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"amount":{"type":"string"},"note":{"type":"string"}},"required":["name"],"additionalProperties":false}},
"steps":{"type":"array","items":{"type":"object","properties":{` + stepProperties + `},"required":["text"],"additionalProperties":false}},
"tips":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}},"sourceUrl":{"type":"string"}`

const recipeInputSchema = `{"type":"object","properties":{` + recipeProperties + `,"allowDuplicate":{"type":"boolean"}},
"required":["title"],"additionalProperties":false}`

const recipeUpdateSchema = `{"type":"object","properties":{"id":{"type":"integer"},` + recipeProperties + `,
"nutrition":{"type":"array","items":{"type":"string","enum":` + nutritionEnum + `}},
"stepEdits":{"type":"array","items":{"type":"object","properties":{"op":{"type":"string","enum":["update","insert","delete"]},"index":{"type":"integer","minimum":0},
"step":{"type":"object","properties":{` + stepProperties + `},"additionalProperties":false}},"required":["op","index"],"additionalProperties":false}}},
"required":["id"],"additionalProperties":false}`

// titleTaken refuses a second copy of a dish: the model used to make one when
// it was asked to change a recipe.
func (m *Module) titleTaken(ctx context.Context, title string) error {
	rows, err := m.q.ListRecipes(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if titleKey(row.Title) == titleKey(title) {
			return httpx.NewError(http.StatusConflict, "recipe_exists", "已经有同名菜谱“"+row.Title+"”，id 是 "+strconv.FormatInt(row.ID, 10)+
				"。修改它用 recipes.update。确实要另建一份时加 allowDuplicate: true")
		}
	}
	return nil
}

func (m *Module) registerActions() {
	m.d.Actions.Register(actions.Action{
		Name:  "recipes.search",
		Title: "查找菜谱",
		Description: "Search the user's recipes. `q` matches the title, summary, ingredient names and tags. `tag` keeps only recipes with that tag. " +
			"Each result has id, title, tags, totalMinutes (minutes, null if unknown) and ingredients (names only). Use recipes.get for the whole recipe.",
		Input:  actions.Schema(`{"type":"object","properties":{"q":{"type":"string"},"tag":{"type":"string"}},"additionalProperties":false}`),
		Effect: actions.Read,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct{ Q, Tag string }
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
			}
			items, _, err := m.list(ctx, in.Q, in.Tag)
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, 0, len(items))
			for _, r := range items {
				names := make([]string, len(r.Ingredients))
				for i, ing := range r.Ingredients {
					names[i] = ing.Name
				}
				out = append(out, map[string]any{"id": r.Id, "title": r.Title, "tags": r.Tags, "totalMinutes": r.TotalMinutes, "ingredients": names})
			}
			return map[string]any{"items": out}, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "recipes.get",
		Title: "查看菜谱",
		Description: "Get one whole recipe by `id`: ingredients (name, amount, note), steps (title, text, timers in seconds, " +
			"ingredients as indexes into the ingredient list), tips in Markdown and tags.",
		Input:  actions.Schema(`{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"],"additionalProperties":false}`),
		Effect: actions.Read,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct{ ID int64 }
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			row, err := m.get(ctx, in.ID)
			if err != nil {
				return nil, err
			}
			return m.viewOne(ctx, row)
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "recipes.create",
		Title: "新建菜谱",
		Description: "Save a recipe the user gave or asked for. Tidy the text into this structure first. title is required. " +
			"Ingredients have name, amount (like \"1 汤匙\") and note (like \"切段\"). Steps have text, an optional title, timers " +
			"(label, seconds, optional maxSeconds when the time is a range) and ingredients (indexes into the ingredient list, from 0). " +
			"Put other remarks in tips as Markdown, also remarks about the whole dish such as 以上调料按口味增减. " +
			"An ingredient a step only takes out or throws away is not one of its ingredients. Give 3 to 6 tags such as taste, cuisine and main ingredient. " +
			"This is only for new recipes: to change a saved one use recipes.update. When a recipe with the same title exists this fails " +
			"and tells its id; set allowDuplicate true only if the user wants a second copy.",
		Input:  actions.Schema(recipeInputSchema),
		Effect: actions.Write,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in api.RecipeInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			var opts struct {
				AllowDuplicate bool `json:"allowDuplicate"`
			}
			if err := json.Unmarshal(raw, &opts); err != nil {
				return nil, err
			}
			if !opts.AllowDuplicate {
				if err := m.titleTaken(ctx, in.Title); err != nil {
					return nil, err
				}
			}
			v, err := m.create(ctx, in)
			m.auditRecipe(ctx, "recipe.create", v.Id, in.Title, "ai", err)
			if err != nil {
				return nil, err
			}
			return v, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "recipes.update",
		Title: "修改菜谱",
		Description: "Change a saved recipe in place. It keeps its id, cooking records, ratings and source note. Use this, not recipes.create, " +
			"whenever the user wants a saved recipe changed. Read it with recipes.get first. Only the fields given change. " +
			"`ingredients` and `steps` replace the whole list; when only `ingredients` is given, the steps follow the ingredients by name. " +
			"To change a few steps give `stepEdits` instead of `steps`: each item has `op` (update, insert or delete) and `index`, " +
			"counted from 0 in the recipe as it is before this call. insert puts a new step before that index (the number of steps appends). " +
			"For update, `step` holds only the fields to change. Ingredient indexes inside steps refer to the new ingredient list when " +
			"`ingredients` is given. Returns id, title and the list of changes.",
		Input:  actions.Schema(recipeUpdateSchema),
		Effect: actions.Write,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in recipeEdit
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != nil {
				return nil, httpx.Invalid("参数格式不正确: " + err.Error())
			}
			v, changes, err := m.edit(ctx, in)
			m.auditRecipe(ctx, "recipe.update", in.ID, v.Title, "ai", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": v.Id, "title": v.Title, "changes": changes}, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "cook_timers.start",
		Title: "开始做菜计时",
		Description: "Start a cooking timer that notifies the user when it runs out. `label` names it (like \"炖煮\"), " +
			"`minutes` is the length and can have decimals (0.5 is 30 seconds). Optional `recipeId` and `stepIndex` (from 0) link it to a recipe step. At most 20 timers can be open.",
		Input:  actions.Schema(`{"type":"object","properties":{"label":{"type":"string"},"minutes":{"type":"number","exclusiveMinimum":0},"recipeId":{"type":"integer"},"stepIndex":{"type":"integer","minimum":0}},"required":["label","minutes"],"additionalProperties":false}`),
		Effect: actions.Write,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				Label     string  `json:"label"`
				Minutes   float64 `json:"minutes"`
				RecipeID  *int64  `json:"recipeId"`
				StepIndex *int    `json:"stepIndex"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			if math.IsNaN(in.Minutes) || in.Minutes <= 0 || in.Minutes > maxTimerSeconds/60 {
				return nil, httpx.Invalid("计时的时长要在 1 秒到 24 小时之间")
			}
			v, err := m.startTimer(ctx, api.CookTimerInput{
				Label: in.Label, Seconds: int(math.Round(in.Minutes * 60)), RecipeId: in.RecipeID, StepIndex: in.StepIndex,
			})
			m.auditTimer(ctx, "cook_timer.create", v.Id, map[string]any{"label": in.Label, "via": "ai"}, err)
			if err != nil {
				return nil, err
			}
			return v, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "meals.log",
		Title: "记一顿饭",
		Description: "Log something the user ate. `slot` is breakfast, lunch, dinner or snack. `date` is YYYY-MM-DD (default today, not in the future). " +
			"Give `recipeId` for a saved recipe (the title defaults to its name) or `title` for anything else. Set `cooked` true only when the user cooked it " +
			"themselves: it counts in the recipe's statistics and checks in the habit chosen in the recipe settings. `rating` is 1 to 5, `note` is free text.",
		Input: actions.Schema(`{"type":"object","properties":{"date":{"type":"string"},"slot":{"type":"string","enum":["breakfast","lunch","dinner","snack"]},` +
			`"recipeId":{"type":"integer"},"title":{"type":"string"},"cooked":{"type":"boolean"},"rating":{"type":"integer","minimum":1,"maximum":5},"note":{"type":"string"}},` +
			`"required":["slot"],"additionalProperties":false}`),
		Effect: actions.Write,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in api.MealInput
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, err
			}
			v, err := m.createMeal(ctx, in)
			m.auditMeal(ctx, "meal.create", v.Id, v.Title, "ai", err)
			if err != nil {
				return nil, err
			}
			return v, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "meals.list",
		Title: "查看饮食记录",
		Description: "List what the user ate in the last `days` days (default 7, at most 90), newest first. Each item has id, date, slot, recipeId, title, " +
			"cooked (made by the user), rating (1 to 5 or null) and note.",
		Input:  actions.Schema(`{"type":"object","properties":{"days":{"type":"integer","minimum":1,"maximum":90}},"additionalProperties":false}`),
		Effect: actions.Read,
		Run: func(ctx context.Context, raw json.RawMessage) (any, error) {
			var in struct {
				Days *int `json:"days"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, err
				}
			}
			days := 7
			if in.Days != nil {
				days = *in.Days
			}
			if days < 1 {
				return nil, httpx.Invalid("天数要在 1 到 90 之间")
			}
			days = min(days, 90)
			end := m.today()
			rows, err := m.q.ListMeals(ctx, db.ListMealsParams{Date: dayKey(end.AddDate(0, 0, -(days - 1))), Date_2: dayKey(end)})
			if err != nil {
				return nil, err
			}
			items := make([]api.Meal, len(rows))
			for i, r := range rows {
				items[i] = mealView(r)
			}
			return map[string]any{"items": items}, nil
		},
	})
	m.d.Actions.Register(actions.Action{
		Name:  "recipes.recommend",
		Title: "推荐今天做什么",
		Description: "Recommend up to 6 saved recipes to cook, scored by the user's diet goal, the weight change of the last 30 days, ratings and what was eaten lately. " +
			"Each item has id, title, tags, nutrition classes (an AI estimate, coarse) and reasons. `context` says which goal was used and the weight change in kg (null if unknown). " +
			"Say that this is a rule-based suggestion, not nutrition advice.",
		Input:  actions.Schema(`{"type":"object","properties":{},"additionalProperties":false}`),
		Effect: actions.Read,
		Run: func(ctx context.Context, _ json.RawMessage) (any, error) {
			rec, err := m.recommendations(ctx)
			if err != nil {
				return nil, err
			}
			items := make([]map[string]any, len(rec.Items))
			for i, it := range rec.Items {
				items[i] = map[string]any{"id": it.Recipe.Id, "title": it.Recipe.Title, "tags": it.Recipe.Tags, "nutrition": it.Recipe.Nutrition, "reasons": it.Reasons}
			}
			return map[string]any{"items": items, "context": rec.Context}, nil
		},
	})
}
