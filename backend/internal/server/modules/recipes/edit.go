package recipes

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/j0x3n/x-console/backend/internal/server/httpx"
	"github.com/j0x3n/x-console/backend/internal/server/modules/recipes/api"
)

// B273: the AI action recipes.update. The pure part (editPatch) turns its
// input into the same patch the PATCH handler saves. The approval card applies
// the input the same way (web/src/features/recipes/diff.ts); both run
// web/src/features/recipes/testdata/edits.json.

// recipeEdit is the input of recipes.update.
type recipeEdit struct {
	ID int64 `json:"id"`
	api.RecipePatch
	StepEdits []stepEdit `json:"stepEdits"`
}

// stepEdit changes one step. Index counts in the recipe before the change.
type stepEdit struct {
	Op    string      `json:"op"`
	Index *int        `json:"index"`
	Step  *stepFields `json:"step"`
}

// stepFields are the fields of a step that were given.
type stepFields struct {
	Title       *string            `json:"title"`
	Text        *string            `json:"text"`
	Timers      *[]api.RecipeTimer `json:"timers"`
	Ingredients *[]int             `json:"ingredients"`
}

const (
	opUpdate = "update"
	opInsert = "insert"
	opDelete = "delete"
)

func (f stepFields) applyTo(s api.RecipeStep) api.RecipeStep {
	if f.Title != nil {
		s.Title = f.Title
	}
	if f.Text != nil {
		s.Text = *f.Text
	}
	if f.Timers != nil {
		s.Timers = f.Timers
	}
	if f.Ingredients != nil {
		s.Ingredients = f.Ingredients
	}
	return s
}

// changed names the fields that were given, for the change summary.
func (f stepFields) changed() []string {
	out := []string{}
	if f.Title != nil {
		out = append(out, "小标题")
	}
	if f.Text != nil {
		out = append(out, "正文")
	}
	if f.Timers != nil {
		out = append(out, "计时")
	}
	if f.Ingredients != nil {
		out = append(out, "食材")
	}
	return out
}

func stepNo(i int) string { return "第 " + strconv.Itoa(i+1) + " 步" }

// applyStepEdits returns the steps after the edits. steps is not changed.
// Several inserts before the same step keep the order they were given in.
func applyStepEdits(steps []api.RecipeStep, edits []stepEdit) ([]api.RecipeStep, error) {
	replace := map[int]stepEdit{}
	inserts := map[int][]api.RecipeStep{}
	for _, e := range edits {
		if e.Index == nil {
			return nil, httpx.Invalid("stepEdits 缺少 index")
		}
		i := *e.Index
		switch e.Op {
		case opInsert:
			if i < 0 || i > len(steps) {
				return nil, httpx.Invalid("插入位置超出范围：" + strconv.Itoa(i))
			}
			if e.Step == nil || e.Step.Text == nil || strings.TrimSpace(*e.Step.Text) == "" {
				return nil, httpx.Invalid("插入的步骤缺少正文")
			}
			inserts[i] = append(inserts[i], e.Step.applyTo(api.RecipeStep{}))
		case opUpdate, opDelete:
			if i < 0 || i >= len(steps) {
				return nil, httpx.Invalid(stepNo(i) + "不存在")
			}
			if _, twice := replace[i]; twice {
				return nil, httpx.Invalid(stepNo(i) + "改了两次")
			}
			if e.Op == opUpdate && (e.Step == nil || len(e.Step.changed()) == 0) {
				return nil, httpx.Invalid(stepNo(i) + "没有要修改的内容")
			}
			replace[i] = e
		default:
			return nil, httpx.Invalid("stepEdits 的 op 只能是 update、insert 或 delete")
		}
	}
	out := []api.RecipeStep{}
	for i := 0; i <= len(steps); i++ {
		out = append(out, inserts[i]...)
		if i == len(steps) {
			break
		}
		e, ok := replace[i]
		switch {
		case !ok:
			out = append(out, steps[i])
		case e.Op == opUpdate:
			out = append(out, e.Step.applyTo(steps[i]))
		}
	}
	return out, nil
}

func nameKey(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// remapIngredients points the steps at a new ingredient list by name. The
// second "盐" goes to the second "盐" when there is one. Names that are gone
// are dropped from the step.
func remapIngredients(steps []api.RecipeStep, before, after []api.RecipeIngredient) []api.RecipeStep {
	at := map[string][]int{}
	for i, in := range after {
		at[nameKey(in.Name)] = append(at[nameKey(in.Name)], i)
	}
	seenBefore := map[string]int{}
	to := map[int]int{}
	for i, in := range before {
		k := nameKey(in.Name)
		if found := at[k]; len(found) > 0 {
			to[i] = found[min(seenBefore[k], len(found)-1)]
		}
		seenBefore[k]++
	}
	out := make([]api.RecipeStep, len(steps))
	for i, s := range steps {
		if s.Ingredients != nil {
			idx := []int{}
			for _, old := range *s.Ingredients {
				if n, ok := to[old]; ok && !slices.Contains(idx, n) {
					idx = append(idx, n)
				}
			}
			s.Ingredients = &idx
		}
		out[i] = s
	}
	return out
}

// editPatch turns the input of recipes.update into a patch of cur. Indexes of
// ingredients in given steps refer to the new ingredient list when there is one.
func editPatch(cur api.Recipe, in recipeEdit) (api.RecipePatch, error) {
	p := in.RecipePatch
	p.SourceNoteId = nil // the source note never changes
	if p.Steps != nil && len(in.StepEdits) > 0 {
		return p, httpx.Invalid("steps 和 stepEdits 不能同时给")
	}
	if p == (api.RecipePatch{}) && len(in.StepEdits) == 0 {
		return p, httpx.Invalid("没有要修改的内容")
	}
	if p.Steps == nil && (p.Ingredients != nil || len(in.StepEdits) > 0) {
		steps := cur.Steps
		if p.Ingredients != nil {
			steps = remapIngredients(steps, cur.Ingredients, *p.Ingredients)
		}
		if len(in.StepEdits) > 0 {
			var err error
			if steps, err = applyStepEdits(steps, in.StepEdits); err != nil {
				return p, err
			}
		}
		p.Steps = &steps
	}
	if p.Steps != nil && len(*p.Steps) == 0 && len(cur.Steps) > 0 {
		return p, httpx.Invalid("不能删掉全部步骤")
	}
	return p, nil
}

// edit saves the input of recipes.update through update, the function behind
// PATCH, and says what changed. The id and the meals of the recipe stay.
func (m *Module) edit(ctx context.Context, in recipeEdit) (api.Recipe, []string, error) {
	row, err := m.get(ctx, in.ID)
	if errors.Is(err, httpx.ErrNotFound) {
		err = httpx.NewError(404, "not_found", "菜谱不存在（id "+strconv.FormatInt(in.ID, 10)+"），可能已经删除")
	}
	if err != nil {
		return api.Recipe{}, nil, err
	}
	cur := m.view(row, mealStat{})
	p, err := editPatch(cur, in)
	if err != nil {
		return api.Recipe{Title: cur.Title}, nil, err
	}
	v, err := m.update(ctx, in.ID, p, false, false)
	if err != nil {
		return v, nil, err
	}
	return v, describeChanges(cur, v, in), nil
}

// describeChanges is the short Chinese summary in the result of recipes.update.
func describeChanges(before, after api.Recipe, in recipeEdit) []string {
	out := []string{}
	text := func(label, a, b string) {
		if a != b {
			out = append(out, label+"："+a+" 改为 "+b)
		}
	}
	changed := func(label string, different bool) {
		if different {
			out = append(out, label+"已修改")
		}
	}
	text("菜名", before.Title, after.Title)
	changed("简介", before.Summary != after.Summary)
	text("份量", before.Servings, after.Servings)
	text("大概用时（分钟）", minutesText(before.TotalMinutes), minutesText(after.TotalMinutes))
	out = append(out, ingredientChanges(before.Ingredients, after.Ingredients)...)
	for _, e := range in.StepEdits {
		i := *e.Index
		switch {
		case e.Op == opDelete:
			out = append(out, "删除原"+stepNo(i))
		case e.Op == opUpdate:
			out = append(out, "修改原"+stepNo(i)+"："+strings.Join(e.Step.changed(), "、"))
		case i == len(before.Steps):
			out = append(out, "在最后增加一步")
		default:
			out = append(out, "在原"+stepNo(i)+"前插入一步")
		}
	}
	if in.Steps != nil {
		out = append(out, "步骤整体替换：原 "+strconv.Itoa(len(before.Steps))+" 步，现 "+strconv.Itoa(len(after.Steps))+" 步")
	}
	changed("备注", before.Tips != after.Tips)
	changed("标签", !slices.Equal(before.Tags, after.Tags))
	changed("营养分类", !slices.Equal(before.Nutrition, after.Nutrition))
	changed("来源链接", before.SourceUrl != after.SourceUrl)
	return out
}

func minutesText(p *int) string {
	if p == nil {
		return "未填写"
	}
	return strconv.Itoa(*p)
}

func ingredientChanges(before, after []api.RecipeIngredient) []string {
	left := map[string][]api.RecipeIngredient{}
	for _, in := range before {
		left[nameKey(in.Name)] = append(left[nameKey(in.Name)], in)
	}
	added, edited, removed := []string{}, []string{}, []string{}
	for _, in := range after {
		k := nameKey(in.Name)
		if len(left[k]) == 0 {
			added = append(added, in.Name)
			continue
		}
		old := left[k][0]
		left[k] = left[k][1:]
		if str(old.Amount) != str(in.Amount) || str(old.Note) != str(in.Note) {
			edited = append(edited, in.Name)
		}
	}
	for _, in := range before {
		k := nameKey(in.Name)
		if len(left[k]) > 0 {
			removed = append(removed, left[k][0].Name)
			left[k] = left[k][1:]
		}
	}
	out := []string{}
	for _, group := range []struct {
		label string
		names []string
	}{{"新增食材", added}, {"删除食材", removed}, {"修改食材", edited}} {
		if len(group.names) > 0 {
			out = append(out, group.label+"："+strings.Join(group.names, "、"))
		}
	}
	return out
}
