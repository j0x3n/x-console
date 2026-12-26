import type { ReactNode } from "react";
import { useT } from "../../contexts/LanguageContext";
import {
  diffIsEmpty,
  type ChangeKind,
  type RecipeDiff,
  type StepDiff,
} from "./diff";
import { NUTRITION_LABELS } from "./pick";
import "./i18n";
import "./recipes.css";

const KINDS: Record<ChangeKind, { label: string; tone: string }> = {
  added: { label: "Diff added", tone: "ok" },
  removed: { label: "Diff removed", tone: "danger" },
  changed: { label: "Diff changed", tone: "warn" },
};

/** 一份菜谱改了什么：基本信息、食材、步骤和计时。 */
export default function RecipeDiffView({ diff }: { diff: RecipeDiff }) {
  const t = useT();
  if (diffIsEmpty(diff))
    return <p className="recipes-muted">{t("No changes")}</p>;
  const names = (list: (keyof typeof NUTRITION_LABELS)[]) =>
    list.map((n) => t(NUTRITION_LABELS[n])).join("、");
  return (
    <div className="recipes-diff">
      {(diff.fields.length > 0 || diff.nutrition) && (
        <section>
          {diff.fields.map((f) => (
            <div key={f.label} className="recipes-diff-item">
              <strong>{t(f.label)}</strong>
              <Values before={f.before} after={f.after} />
            </div>
          ))}
          {diff.nutrition && (
            <div className="recipes-diff-item">
              <strong>{t("Nutrition")}</strong>
              <Values
                before={names(diff.nutrition.before)}
                after={names(diff.nutrition.after)}
              />
            </div>
          )}
        </section>
      )}
      {(diff.ingredients.length > 0 || diff.ingredientsMoved) && (
        <section>
          <h3>{t("Ingredients")}</h3>
          {diff.ingredients.map((i, k) => (
            <div key={k} className="recipes-diff-item">
              <Kind kind={i.kind} />
              <Values before={i.before} after={i.after} />
            </div>
          ))}
          {diff.ingredientsMoved && (
            <p className="recipes-muted">{t("Ingredient order changed")}</p>
          )}
        </section>
      )}
      {diff.steps.length > 0 && (
        <section>
          <h3>{t("Recipe steps")}</h3>
          {diff.steps.map((s) => (
            <Step key={`${s.kind}${s.no}`} step={s} />
          ))}
        </section>
      )}
    </div>
  );
}

function Kind({ kind, children }: { kind: ChangeKind; children?: ReactNode }) {
  const t = useT();
  return (
    <span className={`xc-badge ${KINDS[kind].tone}`}>
      {t(KINDS[kind].label)}
      {children}
    </span>
  );
}

/** 改前改后。一边为空时只显示另一边，一样时不加标记。 */
function Values({ before, after }: { before: string; after: string }) {
  if (before === after) return <span>{after}</span>;
  return (
    <>
      {before && <del>{before}</del>}
      {after && <ins>{after}</ins>}
    </>
  );
}

function Step({ step: { kind, no, before, after } }: { step: StepDiff }) {
  const t = useT();
  const rows = [
    { label: "Step title", key: "title" },
    { label: "", key: "text" },
    { label: "Timer", key: "timers" },
    { label: "Ingredients", key: "ingredients" },
  ] as const;
  return (
    <div className="recipes-diff-item">
      <Kind kind={kind}> · {t("Step number").replace("N", String(no))}</Kind>
      {rows.map(({ label, key }) => {
        const a = before?.[key] ?? "";
        const b = after?.[key] ?? "";
        if (!a && !b) return null;
        return (
          <div key={key} className="recipes-diff-row">
            {label && <small>{t(label)}</small>}
            <Values before={a} after={b} />
          </div>
        );
      })}
    </div>
  );
}
