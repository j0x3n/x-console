import { describe, expect, it } from "vitest";
import type { RecipeInput } from "./api";
import { applyRecipeEdit, diffIsEmpty, diffRecipe } from "./diff";
import { toDraft, type Draft } from "./logic";
import data from "./testdata/edits.json";

const recipe = () => toDraft(data.recipe as RecipeInput);

/** 和用例文件里一样的写法。 */
function shape(d: Draft): Record<string, unknown> {
  return {
    ingredients: d.ingredients.map((i) => `${i.name} ${i.amount}`.trim()),
    steps: d.steps.map((s) => [
      s.title,
      s.text,
      (s.timers ?? []).map((t) => [t.label, t.seconds]),
      s.ingredients,
    ]),
  };
}

// 后端的 edit_test.go 用同一份用例跑 recipes.update。
describe("B273 应用 recipes.update 的参数", () => {
  for (const c of data.cases as {
    name: string;
    input: Record<string, unknown>;
    error?: string;
    want?: Record<string, unknown>;
  }[])
    it(c.name, () => {
      if (c.error) {
        expect(() => applyRecipeEdit(recipe(), c.input)).toThrow(c.error);
        return;
      }
      const got = shape(applyRecipeEdit(recipe(), c.input));
      for (const [key, want] of Object.entries(c.want!))
        expect(got[key]).toEqual(want);
    });
});

describe("B273 改动对比", () => {
  const before = recipe();
  const diffOf = (input: Record<string, unknown>) =>
    diffRecipe(before, applyRecipeEdit(before, input));

  it("改复炸步骤和计时，只列出这一步", () => {
    const diff = diffOf(data.cases[0].input);
    expect(diff.fields).toEqual([]);
    expect(diff.ingredients).toEqual([]);
    expect(diff.steps).toHaveLength(1);
    expect(diff.steps[0]).toMatchObject({
      kind: "changed",
      no: 3,
      before: { text: "油温升高后土豆复炸 30 秒", timers: "复炸 30 秒" },
      after: { text: "油温升高后土豆复炸 1 分钟至金黄", timers: "复炸 1 分钟" },
    });
  });

  it("插入和删除按内容对齐，没动的步骤不列", () => {
    const diff = diffOf({
      stepEdits: [
        { op: "delete", index: 0 },
        { op: "insert", index: 3, step: { text: "撒香菜出锅" } },
      ],
    });
    expect(diff.steps.map((s) => [s.kind, s.no])).toEqual([
      ["removed", 1],
      ["added", 3],
    ]);
  });

  it("食材的增删改", () => {
    const diff = diffOf({
      ingredients: [
        { name: "虾", amount: "600 克" },
        ...before.ingredients.slice(1, 4),
        { name: "蒜", amount: "3 瓣" },
      ],
    });
    expect(diff.ingredients).toEqual([
      { kind: "changed", before: "虾 500 克", after: "虾 600 克" },
      { kind: "added", before: "", after: "蒜 3 瓣" },
      { kind: "removed", before: "盐 1 勺", after: "" },
    ]);
    // 删掉的盐也从翻炒那一步里去掉
    expect(diff.steps.map((s) => [s.kind, s.no])).toEqual([["changed", 4]]);
  });

  it("没有改动时是空的", () => {
    expect(diffIsEmpty(diffRecipe(before, recipe()))).toBe(true);
  });
});
