import { useEffect, useState, type FormEvent } from "react";
import {
  AlertTriangle,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  Zap,
} from "lucide-react";
import { errorMessage } from "../../../api/client";
import { confirmAction } from "../../../components/ui/ConfirmDialog";
import Dialog from "../../../components/ui/Dialog";
import MoreMenu from "../../../components/ui/MoreMenu";
import { Segmented } from "../../../components/ui/Toolbar";
import { useLanguage, useT } from "../../../contexts/LanguageContext";
import { toast } from "../../../hooks/useToast";
import { relativeTime } from "../../../lib/time";
import {
  useAiModels,
  useModelSettings,
  useProviderMutations,
  useSaveModelSettings,
  useSetModelSpec,
  type AiModel,
  type AiModelSettings,
  type AiPermission,
  type AiProvider,
  type ModelRef,
  type ReasoningEffort,
} from "../api";
import ModelPicker from "./ModelPicker";
import NotesAiCard from "./NotesAiCard";
import MemoryCard from "./MemoryCard";
import WebSearchCard from "./WebSearchCard";
import ProviderDialog from "./ProviderDialog";
import { canUseTools, findModel, isJevModel } from "./models";

const EFFORTS: { value: ReasoningEffort; label: string }[] = [
  { value: "off", label: "Off" },
  { value: "low", label: "Low" },
  { value: "medium", label: "Medium" },
  { value: "high", label: "High" },
];

/** 设置 → AI（B32）：供应商、两个模型、思考程度、记忆、笔记。用量在同一页下面（B180）。 */
export default function AiSettingsView({
  providers,
}: {
  providers: AiProvider[];
}) {
  const models = useAiModels();
  const settings = useModelSettings();
  return (
    <div className="settings-grid">
      <ProvidersCard providers={providers} />
      {settings.data && (
        <ModelsCard
          initial={settings.data}
          providers={providers}
          models={models.data ?? []}
        />
      )}
      <MemoryCard />
      <WebSearchCard />
      <NotesAiCard />
    </div>
  );
}

function ProvidersCard({ providers }: { providers: AiProvider[] }) {
  const t = useT();
  const language = useLanguage();
  const ops = useProviderMutations();
  const [editing, setEditing] = useState<AiProvider | "new" | null>(null);

  const test = (p: AiProvider) =>
    ops.test.mutate(p.id, {
      onSuccess: (r) =>
        toast({
          message: `${p.name}: ${r.message}`,
          tone: r.ok ? "ok" : "error",
        }),
      onError: (err) => toast({ message: errorMessage(err), tone: "error" }),
    });
  const refresh = (p: AiProvider) =>
    ops.refresh.mutate(p.id, {
      onSuccess: (list) => toast(`${p.name}: ${list.length} ${t("models")}`),
      onError: (err) => toast({ message: errorMessage(err), tone: "error" }),
    });
  const remove = async (p: AiProvider) =>
    (await confirmAction({
      title: `${t("Delete provider")}“${p.name}”？`,
      description: t("Models that use it are cleared from the settings."),
    })) &&
    ops.remove.mutate(p.id, {
      onError: (err) => toast({ message: errorMessage(err), tone: "error" }),
    });

  return (
    <section className="xc-card">
      <div className="xc-card-head">
        <h2>{t("Providers")}</h2>
        <button className="xc-btn small" onClick={() => setEditing("new")}>
          <Plus size={14} /> {t("Add provider")}
        </button>
      </div>
      {providers.length === 0 ? (
        <p className="xc-muted">
          {t(
            "Add an OpenAI compatible provider, such as OpenAI, DeepSeek, OpenRouter or a local Ollama.",
          )}
        </p>
      ) : (
        <ul className="ai-providers">
          {providers.map((p) => (
            <li key={p.id}>
              <div className="ai-provider-main">
                <strong>{p.name}</strong>
                <span className="xc-mono xc-muted">{p.baseUrl}</span>
                <span className="ai-provider-meta">
                  {p.modelCount} {t("models")}
                  {p.modelsRefreshedAt &&
                    ` · ${t("Refreshed")} ${relativeTime(p.modelsRefreshedAt, language)}`}
                  {!p.hasApiKey && ` · ${t("No key")}`}
                  {p.apiStyle === "responses" && " · Responses"}
                  {p.apiStyle === "jev" && " · Jev"}
                </span>
                {p.lastError && (
                  <span className="xc-error-text ai-provider-error">
                    <AlertTriangle size={12} /> {p.lastError}
                  </span>
                )}
              </div>
              <button
                className="xc-btn small"
                disabled={ops.test.isPending}
                onClick={() => test(p)}
              >
                <Zap size={13} /> {t("Test")}
              </button>
              <MoreMenu
                label={`${t("More")}: ${p.name}`}
                title={p.name}
                items={[
                  {
                    key: "refresh",
                    label: t("Refresh model list"),
                    icon: <RefreshCw size={14} />,
                    onSelect: () => refresh(p),
                  },
                  {
                    key: "edit",
                    label: t("Edit"),
                    icon: <Pencil size={14} />,
                    onSelect: () => setEditing(p),
                  },
                  {
                    key: "delete",
                    label: t("Delete"),
                    icon: <Trash2 size={14} />,
                    danger: true,
                    onSelect: () => void remove(p),
                  },
                ]}
              />
            </li>
          ))}
        </ul>
      )}
      <ProviderDialog
        open={editing !== null}
        onClose={() => setEditing(null)}
        provider={editing === "new" || editing === null ? undefined : editing}
      />
    </section>
  );
}

function ModelsCard({
  initial,
  providers,
  models,
}: {
  initial: AiModelSettings;
  providers: AiProvider[];
  models: AiModel[];
}) {
  const t = useT();
  const save = useSaveModelSettings();
  const [fast, setFast] = useState<ModelRef | undefined>(initial.fast);
  const [agent, setAgent] = useState<ModelRef | undefined>(initial.agent);
  const [mailTriage, setMailTriage] = useState<ModelRef | undefined>(
    initial.mailTriage,
  );
  const [effort, setEffort] = useState<ReasoningEffort>(
    initial.reasoningEffort,
  );
  const [fastEffort, setFastEffort] = useState<ReasoningEffort>(
    initial.fastReasoningEffort,
  );
  // B60：新对话的默认权限，替代原来的“所有写操作都先确认”。
  const [defaultPerm, setDefaultPerm] = useState<AiPermission>(
    initial.defaultPermission ??
      (initial.confirmAllWrites ? "manual" : "write"),
  );
  const [turns, setTurns] = useState(initial.maxToolTurns ?? 100);
  const [spec, setSpec] = useState<AiModel | null>(null);
  useEffect(() => {
    setFast(initial.fast);
    setAgent(initial.agent);
    setMailTriage(initial.mailTriage);
    setEffort(initial.reasoningEffort);
    setFastEffort(initial.fastReasoningEffort);
    setDefaultPerm(
      initial.defaultPermission ??
        (initial.confirmAllWrites ? "manual" : "write"),
    );
    setTurns(initial.maxToolTurns ?? 100);
  }, [initial]);

  const agentModel = findModel(models, agent);
  const noReasoning = agentModel?.reasoning === false;
  // 快速模型不选时用 Agent 模型。
  const fastModel = fast ? findModel(models, fast) : agentModel;
  const fastNoReasoning = fastModel?.reasoning === false;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      {
        fast: fast ?? null,
        agent: agent ?? null,
        mailTriage: mailTriage ?? null,
        reasoningEffort: noReasoning ? "off" : effort,
        fastReasoningEffort: fastNoReasoning ? "off" : fastEffort,
        defaultPermission: defaultPerm,
        confirmAllWrites: defaultPerm === "manual",
        maxToolTurns: turns,
      },
      {
        onSuccess: () => toast(t("Saved")),
        onError: (err) => toast({ message: errorMessage(err), tone: "error" }),
      },
    );
  };

  return (
    <form className="xc-card" onSubmit={submit}>
      <div className="xc-card-head">
        <h2>{t("Models")}</h2>
      </div>
      {initial.legacyAnthropic && (
        <p className="ai-notice">
          <AlertTriangle size={14} />
          {t(
            "AI now uses OpenAI compatible APIs. The old Anthropic settings are no longer used. Add a provider and choose models again.",
          )}
        </p>
      )}
      <div className="settings-form">
        <div className="xc-field">
          <span>{t("Agent model")}</span>
          <ModelPicker
            label={t("Agent model")}
            value={agent}
            onChange={setAgent}
            models={models}
            providers={providers}
            disabled={(m) =>
              isJevModel(providers, m)
                ? t("Jev only classifies. It cannot chat.")
                : canUseTools(m)
                  ? null
                  : t("No tool calls")
            }
            onFillSpec={setSpec}
          />
          <small>
            {t(
              "Used by the AI panel, automations and the server Agent tab. It must support tool calls.",
            )}
          </small>
        </div>
        <div className="xc-field">
          <span>{t("Reasoning effort")}</span>
          <div className={noReasoning ? "ai-disabled" : undefined}>
            <Segmented
              label={t("Reasoning effort")}
              value={noReasoning ? "off" : effort}
              onChange={(v) => !noReasoning && setEffort(v)}
              options={EFFORTS.map((o) => ({
                value: o.value,
                label: t(o.label),
              }))}
            />
          </div>
          {noReasoning && (
            <small>{t("This model does not support reasoning.")}</small>
          )}
          {initial.reasoningUnsupported && !noReasoning && (
            <small className="ai-warn">
              {t(
                "This API rejected the reasoning effort, so it is sent without it.",
              )}
            </small>
          )}
        </div>
        <div className="xc-field">
          <span>{t("Fast model")}</span>
          <ModelPicker
            label={t("Fast model")}
            value={fast}
            onChange={setFast}
            models={models}
            providers={providers}
            allowNone={t("Same as the Agent model")}
            disabled={(m) =>
              isJevModel(providers, m)
                ? t("Jev only classifies. It cannot chat.")
                : null
            }
            onFillSpec={setSpec}
          />
          <small>
            {t("Used for note titles and tags, and to polish the daily brief.")}
          </small>
        </div>
        <div className="xc-field">
          <span>{t("Fast model reasoning effort")}</span>
          <div className={fastNoReasoning ? "ai-disabled" : undefined}>
            <Segmented
              label={t("Fast model reasoning effort")}
              value={fastNoReasoning ? "off" : fastEffort}
              onChange={(v) => !fastNoReasoning && setFastEffort(v)}
              options={EFFORTS.map((o) => ({
                value: o.value,
                label: t(o.label),
              }))}
            />
          </div>
          {fastNoReasoning ? (
            <small>{t("This model does not support reasoning.")}</small>
          ) : (
            <small>
              {t("Off is quickest. Turn it up for polishing long notes.")}
            </small>
          )}
        </div>
        <div className="xc-field">
          <span>{t("Mail sorting model")}</span>
          <ModelPicker
            label={t("Mail sorting model")}
            value={mailTriage}
            onChange={setMailTriage}
            models={models}
            providers={providers}
            allowNone={t("Use the fast model")}
            disabled={(m) =>
              isJevModel(providers, m)
                ? null
                : t("Only a Jev model can be selected here.")
            }
          />
          <small>
            {t(
              "Jev picks the category and whether a decision is needed. The fast model still writes the summary and dates.",
            )}
          </small>
        </div>
        <label className="xc-field">
          <span>{t("Tool call limit")}</span>
          <input
            className="xc-input"
            type="number"
            min={10}
            max={300}
            required
            value={turns || ""}
            onChange={(e) => setTurns(Number(e.target.value))}
          />
          <small>
            {t(
              "10 to 300 rounds per reply. At the limit it reports what is done and what is left.",
            )}
          </small>
        </label>
        <label className="xc-field">
          <span>{t("Default permission for new chats")}</span>
          <select
            className="xc-select"
            value={defaultPerm}
            onChange={(e) => setDefaultPerm(e.target.value as AiPermission)}
          >
            <option value="manual">
              {t("Manual: ask before every change")}
            </option>
            <option value="write">
              {t("Write: changes run, deletes and risky actions ask")}
            </option>
            <option value="all">
              {t(
                "Allow all: runs without asking, destructive commands still ask",
              )}
            </option>
          </select>
          <small>
            {t("Changing the permission in a chat also changes this default.")}
          </small>
        </label>
      </div>
      <div className="ai-form-actions">
        <button className="xc-btn primary" disabled={save.isPending}>
          {t("Save")}
        </button>
      </div>
      <SpecDialog model={spec} onClose={() => setSpec(null)} />
    </form>
  );
}

/** 规格未知的模型，手动填上下文长度和能力。 */
function SpecDialog({
  model,
  onClose,
}: {
  model: AiModel | null;
  onClose: () => void;
}) {
  const t = useT();
  const setSpec = useSetModelSpec();
  const [context, setContext] = useState("");
  const [tools, setTools] = useState(true);
  const [reasoning, setReasoning] = useState(false);
  useEffect(() => {
    setContext(model?.contextWindow ? String(model.contextWindow) : "");
    setTools(model?.toolCall ?? true);
    setReasoning(model?.reasoning ?? false);
  }, [model]);
  const n = Number(context);
  return (
    <Dialog
      open={!!model}
      onClose={onClose}
      title={model?.id ?? ""}
      description={t(
        "models.dev has no spec for this model. Fill it in yourself.",
      )}
    >
      <label className="xc-field">
        <span>{t("Context length")}</span>
        <input
          className="xc-input"
          inputMode="numeric"
          value={context}
          onChange={(e) => setContext(e.target.value.replace(/\D/g, ""))}
          placeholder="128000"
        />
      </label>
      <label className="xc-check">
        <input
          type="checkbox"
          checked={tools}
          onChange={(e) => setTools(e.target.checked)}
        />
        <span>{t("Supports tool calls")}</span>
      </label>
      <label className="xc-check">
        <input
          type="checkbox"
          checked={reasoning}
          onChange={(e) => setReasoning(e.target.checked)}
        />
        <span>{t("Supports reasoning")}</span>
      </label>
      <div className="xc-dialog-actions">
        <button type="button" className="xc-btn" onClick={onClose}>
          {t("Cancel")}
        </button>
        <button
          type="button"
          className="xc-btn primary"
          disabled={setSpec.isPending || !model}
          onClick={() =>
            model &&
            setSpec.mutate(
              {
                providerId: model.providerId,
                modelId: model.id,
                contextWindow: n > 0 ? n : undefined,
                toolCall: tools,
                reasoning,
              },
              {
                onSuccess: () => {
                  toast(t("Saved"));
                  onClose();
                },
                onError: (err) =>
                  toast({ message: errorMessage(err), tone: "error" }),
              },
            )
          }
        >
          {t("Save")}
        </button>
      </div>
    </Dialog>
  );
}
