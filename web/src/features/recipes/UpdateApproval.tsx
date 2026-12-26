import { ApiError, errorMessage } from "../../api/client";
import { useT } from "../../contexts/LanguageContext";
import { useRecipe, type Recipe } from "./api";
import { applyRecipeEdit, diffRecipe } from "./diff";
import { toDraft } from "./logic";
import RecipeDiffView from "./RecipeDiffView";
import "./i18n";
import "./recipes.css";

/** AI 待确认的 recipes.update（B273）：批准前看改了什么。 */
export default function UpdateApproval({
  input,
}: {
  input: Record<string, unknown>;
}) {
  const t = useT();
  const id = typeof input.id === "number" && input.id > 0 ? input.id : 0;
  const recipe = useRecipe(id);
  const missing = (
    <p className="xc-error-text">{t("This recipe no longer exists.")}</p>
  );
  if (!id) return missing;
  if (recipe.isPending) return <p className="recipes-muted">{t("Loading")}</p>;
  if (recipe.isError)
    return recipe.error instanceof ApiError && recipe.error.status === 404 ? (
      missing
    ) : (
      <p className="xc-error-text">{errorMessage(recipe.error)}</p>
    );
  return <Changes recipe={recipe.data} input={input} />;
}

function Changes({
  recipe,
  input,
}: {
  recipe: Recipe;
  input: Record<string, unknown>;
}) {
  const t = useT();
  const before = toDraft(recipe);
  let diff;
  try {
    diff = diffRecipe(before, applyRecipeEdit(before, input));
  } catch (error) {
    return (
      <p className="xc-error-text">
        {t("These changes cannot be applied")}：{errorMessage(error)}
      </p>
    );
  }
  return (
    <div className="recipes-approval">
      <strong>{recipe.title}</strong>
      <RecipeDiffView diff={diff} />
    </div>
  );
}
