import type { RecipeNutrition, RecipeStep } from "./api";
import { durationLabel } from "./durations";
import { toDraft, type Draft } from "./logic";

/*
 * 菜谱改动（B273），都是纯函数。编辑页的“查看改动”和 AI 待确认卡片共用。
 * applyRecipeEdit 和后端 edit.go 是同一套规则，两边的测试都读 testdata/edits.json。
 */

type Fields = Record<string, unknown>;

const given = (v: unknown) => v !== undefined && v !== null;
const BAD_INPUT = "参数格式不正确";

function object(v: unknown): Fields {
  if (typeof v !== "object" || v === null || Array.isArray(v))
    throw new Error(BAD_INPUT);
  return v as Fields;
}

function list(v: unknown): unknown[] {
  if (!Array.isArray(v)) throw new Error(BAD_INPUT);
  return v;
}

const stepNo = (i: number) => `第 ${i + 1} 步`;

const STEP_FIELDS = ["title", "text", "timers", "ingredients"] as const;

/** 一步里给了的字段。 */
function stepFields(v: unknown): Partial<RecipeStep> {
  const raw = given(v) ? object(v) : {};
  return Object.fromEntries(
    STEP_FIELDS.filter((k) => given(raw[k])).map((k) => [k, raw[k]]),
  );
}

/** 同 applyStepEdits：下标按修改前算，同一位置的多个插入保持顺序。 */
function applyStepEdits(steps: RecipeStep[], edits: unknown[]): RecipeStep[] {
  const replace = new Map<number, RecipeStep | null>();
  const inserts = new Map<number, RecipeStep[]>();
  for (const raw of edits) {
    const e = object(raw);
    if (typeof e.index !== "number") throw new Error("stepEdits 缺少 index");
    const i = e.index;
    const fields = stepFields(e.step);
    if (e.op === "insert") {
      if (i < 0 || i > steps.length) throw new Error(`插入位置超出范围：${i}`);
      if (!String(fields.text ?? "").trim())
        throw new Error("插入的步骤缺少正文");
      inserts.set(i, [...(inserts.get(i) ?? []), fields as RecipeStep]);
    } else if (e.op === "update" || e.op === "delete") {
      if (i < 0 || i >= steps.length) throw new Error(`${stepNo(i)}不存在`);
      if (replace.has(i)) throw new Error(`${stepNo(i)}改了两次`);
      if (e.op === "update" && Object.keys(fields).length === 0)
        throw new Error(`${stepNo(i)}没有要修改的内容`);
      replace.set(i, e.op === "update" ? { ...steps[i], ...fields } : null);
    } else {
      throw new Error("stepEdits 的 op 只能是 update、insert 或 delete");
    }
  }
  const out: RecipeStep[] = [];
  for (let i = 0; i <= steps.length; i++) {
    out.push(...(inserts.get(i) ?? []));
    if (i === steps.length) break;
    const next = replace.get(i);
    if (next === undefined) out.push(steps[i]);
    else if (next !== null) out.push(next);
  }
  return out;
}

const nameKey = (s: string) => s.trim().toLowerCase();

/** 同 remapIngredients：换了食材清单后，步骤按名称重新对应。 */
function remapIngredients(
  steps: RecipeStep[],
  before: Draft["ingredients"],
  after: Draft["ingredients"],
): RecipeStep[] {
  const at = new Map<string, number[]>();
  after.forEach((ing, i) => {
    const k = nameKey(ing.name);
    at.set(k, [...(at.get(k) ?? []), i]);
  });
  const seen = new Map<string, number>();
  const to = new Map<number, number>();
  before.forEach((ing, i) => {
    const k = nameKey(ing.name);
    const found = at.get(k);
    const n = seen.get(k) ?? 0;
    if (found) to.set(i, found[Math.min(n, found.length - 1)]);
    seen.set(k, n + 1);
  });
  return steps.map((s) => ({
    ...s,
    ingredients: [
      ...new Set(
        (s.ingredients ?? []).flatMap((i) => {
          const n = to.get(i);
          return n === undefined ? [] : [n];
        }),
      ),
    ],
  }));
}

/** 和后端保存时一样去掉首尾空格，并检查步骤。 */
function cleaned(d: Draft): Draft {
  if (!d.title.trim()) throw new Error("菜名不能为空");
  const blank = d.ingredients.findIndex((i) => !i.name.trim());
  if (blank >= 0) throw new Error(`第 ${blank + 1} 个食材的名称不能为空`);
  return {
    ...d,
    title: d.title.trim(),
    summary: d.summary.trim(),
    servings: d.servings.trim(),
    tips: d.tips.trim(),
    sourceUrl: d.sourceUrl.trim(),
    tags: d.tags
      .map((x) => x.trim())
      .filter(
        (x, i, all) =>
          x && all.findIndex((y) => y.toLowerCase() === x.toLowerCase()) === i,
      ),
    nutrition: d.nutrition.includes("high_fat")
      ? d.nutrition.filter((n) => n !== "low_fat")
      : d.nutrition,
    ingredients: d.ingredients.map((i) => ({
      name: i.name.trim(),
      amount: (i.amount ?? "").trim(),
      note: (i.note ?? "").trim(),
    })),
    steps: d.steps.map((s, i) => {
      const used = s.ingredients ?? [];
      if (used.some((k) => k < 0 || k >= d.ingredients.length))
        throw new Error(`${stepNo(i)}用到的食材超出了食材清单`);
      if (new Set(used).size !== used.length)
        throw new Error(`${stepNo(i)}用到的食材重复了`);
      const text = String(s.text ?? "").trim();
      if (!text) throw new Error(`${stepNo(i)}的正文不能为空`);
      return { ...s, title: (s.title ?? "").trim(), text };
    }),
  };
}

const PATCH_FIELDS = [
  "title",
  "summary",
  "servings",
  "totalMinutes",
  "ingredients",
  "steps",
  "tips",
  "tags",
  "nutrition",
  "sourceUrl",
] as const;

/** recipes.update 的参数应用到现有菜谱上的结果。应用不了时抛错。 */
export function applyRecipeEdit(before: Draft, input: Fields): Draft {
  const patch: Fields = Object.fromEntries(
    PATCH_FIELDS.filter((k) => given(input[k])).map((k) => [k, input[k]]),
  );
  const edits = given(input.stepEdits) ? list(input.stepEdits) : [];
  if (patch.steps && edits.length > 0)
    throw new Error("steps 和 stepEdits 不能同时给");
  if (Object.keys(patch).length === 0 && edits.length === 0)
    throw new Error("没有要修改的内容");
  for (const k of ["ingredients", "steps", "tags", "nutrition"])
    if (patch[k]) list(patch[k]);
  const next = toDraft({ ...before, ...patch });
  if (!patch.steps) {
    let steps = before.steps;
    if (patch.ingredients)
      steps = remapIngredients(steps, before.ingredients, next.ingredients);
    next.steps = toDraft({
      title: "",
      steps: applyStepEdits(steps, edits),
    }).steps;
  }
  if (next.steps.length === 0 && before.steps.length > 0)
    throw new Error("不能删掉全部步骤");
  return cleaned(next);
}

// ---------- 差异 ----------

export type ChangeKind = "added" | "removed" | "changed";

export interface FieldDiff {
  /** 字段名的英文键，中文在 i18n.ts */
  label: string;
  before: string;
  after: string;
}

export interface IngredientDiff {
  kind: ChangeKind;
  before: string;
  after: string;
}

export interface StepView {
  title: string;
  text: string;
  timers: string;
  ingredients: string;
}

export interface StepDiff {
  kind: ChangeKind;
  /** 删掉的步骤是原来的序号，其他是修改后的序号 */
  no: number;
  before: StepView | null;
  after: StepView | null;
}

export interface RecipeDiff {
  fields: FieldDiff[];
  nutrition: { before: RecipeNutrition[]; after: RecipeNutrition[] } | null;
  ingredients: IngredientDiff[];
  ingredientsMoved: boolean;
  steps: StepDiff[];
}

export function diffIsEmpty(d: RecipeDiff): boolean {
  return (
    d.fields.length === 0 &&
    !d.nutrition &&
    d.ingredients.length === 0 &&
    !d.ingredientsMoved &&
    d.steps.length === 0
  );
}

function ingredientText(i: Draft["ingredients"][number]): string {
  const head = [i.name, i.amount].filter(Boolean).join(" ");
  return i.note ? `${head}（${i.note}）` : head;
}

function diffIngredients(before: Draft, after: Draft) {
  const left = new Map<string, number[]>();
  before.ingredients.forEach((ing, i) => {
    const k = nameKey(ing.name);
    left.set(k, [...(left.get(k) ?? []), i]);
  });
  const out: IngredientDiff[] = [];
  const kept: number[] = [];
  for (const ing of after.ingredients) {
    const i = left.get(nameKey(ing.name))?.shift();
    if (i === undefined) {
      out.push({ kind: "added", before: "", after: ingredientText(ing) });
      continue;
    }
    kept.push(i);
    const was = ingredientText(before.ingredients[i]);
    if (was !== ingredientText(ing))
      out.push({ kind: "changed", before: was, after: ingredientText(ing) });
  }
  for (const i of [...left.values()].flat().sort((a, b) => a - b))
    out.push({
      kind: "removed",
      before: ingredientText(before.ingredients[i]),
      after: "",
    });
  return {
    ingredients: out,
    ingredientsMoved: kept.some((v, k) => k > 0 && v < kept[k - 1]),
  };
}

function stepView(d: Draft, s: RecipeStep): StepView {
  return {
    title: s.title ?? "",
    text: s.text,
    timers: (s.timers ?? [])
      .map(
        (t) =>
          `${t.label} ${durationLabel(t.seconds)}` +
          (t.maxSeconds ? ` – ${durationLabel(t.maxSeconds)}` : ""),
      )
      .join("，"),
    ingredients: (s.ingredients ?? [])
      .map((i) => d.ingredients[i]?.name)
      .filter(Boolean)
      .sort()
      .join("、"),
  };
}

function bigrams(s: string): Set<string> {
  const chars = [...s.replace(/\s/g, "")];
  return new Set(chars.slice(1).map((c, i) => chars[i] + c));
}

/** 两步有多像。0 表示不是同一步，2 表示完全没变。 */
function likeness(a: StepView, b: StepView): number {
  if (STEP_FIELDS.every((k) => a[k] === b[k])) return 2;
  const x = bigrams(a.text);
  const y = bigrams(b.text);
  const shared = [...x].filter((g) => y.has(g)).length;
  let score = shared ? (2 * shared) / (x.size + y.size) : 0;
  if (a.title && a.title === b.title) score = Math.max(score, 0.5);
  return score >= 0.3 ? score : 0;
}

/** 按顺序对齐两份步骤，让配上的步骤总体最像；配不上的算删除或新增。 */
function diffSteps(a: StepView[], b: StepView[]): StepDiff[] {
  const score = a.map((x) => b.map((y) => likeness(x, y)));
  const best = Array.from({ length: a.length + 1 }, () =>
    new Array<number>(b.length + 1).fill(0),
  );
  for (let i = a.length - 1; i >= 0; i--)
    for (let j = b.length - 1; j >= 0; j--)
      best[i][j] = Math.max(
        best[i + 1][j],
        best[i][j + 1],
        score[i][j] ? best[i + 1][j + 1] + score[i][j] : 0,
      );
  const out: StepDiff[] = [];
  let i = 0;
  let j = 0;
  while (i < a.length || j < b.length) {
    if (
      i < a.length &&
      j < b.length &&
      score[i][j] &&
      best[i][j] === best[i + 1][j + 1] + score[i][j]
    ) {
      if (score[i][j] < 2)
        out.push({ kind: "changed", no: j + 1, before: a[i], after: b[j] });
      i++;
      j++;
    } else if (
      j >= b.length ||
      (i < a.length && best[i][j] === best[i + 1][j])
    ) {
      out.push({ kind: "removed", no: i + 1, before: a[i], after: null });
      i++;
    } else {
      out.push({ kind: "added", no: j + 1, before: null, after: b[j] });
      j++;
    }
  }
  return out;
}

const FIELDS: [string, (d: Draft) => string][] = [
  ["Recipe name", (d) => d.title],
  ["Summary", (d) => d.summary],
  ["Servings", (d) => d.servings],
  ["Time needed (minutes)", (d) => String(d.totalMinutes ?? "")],
  ["Tags", (d) => d.tags.join("、")],
  ["Source link", (d) => d.sourceUrl],
  ["Notes and tips", (d) => d.tips.trim()],
];

export function diffRecipe(before: Draft, after: Draft): RecipeDiff {
  const fields = FIELDS.map(([label, read]) => ({
    label,
    before: read(before),
    after: read(after),
  })).filter((f) => f.before !== f.after);
  const sameNutrition =
    [...before.nutrition].sort().join() === [...after.nutrition].sort().join();
  return {
    fields,
    nutrition: sameNutrition
      ? null
      : { before: before.nutrition, after: after.nutrition },
    ...diffIngredients(before, after),
    steps: diffSteps(
      before.steps.map((s) => stepView(before, s)),
      after.steps.map((s) => stepView(after, s)),
    ),
  };
}
