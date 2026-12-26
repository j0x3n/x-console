import { describe, expect, it } from "vitest";
import { stepIngredients } from "./logic";
import { toggleNutrition } from "./pick";
import { onlyTakenOut, stripTipsHeading } from "./rules";
import cases from "./testdata/rules.json";

// 后端的 rules_test.go 跑同一份用例。
describe("B274 菜谱文字规则", () => {
  it("只是捞出、倒掉的食材不算这一步要加", () => {
    for (const [text, name, want] of cases.takenOut as [
      string,
      string,
      boolean,
    ][])
      expect(onlyTakenOut(text, name), `${text} / ${name}`).toBe(want);
  });

  it("去掉开头重复的标题", () => {
    for (const [from, want] of cases.tips)
      expect(stripTipsHeading(from), from).toBe(want);
  });

  it("步骤没标食材时按名字找，捞出的不算", () => {
    const ingredients = [{ name: "花椒" }, { name: "虾" }];
    const step = { text: "捞出花椒，下虾翻炒", ingredients: [] };
    expect(stepIngredients(step, ingredients)).toEqual([1]);
    // 数据里标了的照标的显示
    expect(stepIngredients({ ...step, ingredients: [0] }, ingredients)).toEqual(
      [0],
    );
  });

  it("高脂和少油只能选一个", () => {
    expect(toggleNutrition(["low_fat"], "high_fat")).toEqual(["high_fat"]);
    expect(toggleNutrition(["high_fat"], "low_fat")).toEqual(["low_fat"]);
    expect(toggleNutrition(["high_fat"], "high_sodium")).toEqual([
      "high_sodium",
      "high_fat",
    ]);
  });
});
