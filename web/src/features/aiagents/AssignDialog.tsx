import { useState } from "react";
import { Link, useNavigate } from "react-router";
import Dialog from "../../components/ui/Dialog";
import MarkdownEditor from "../../components/markdown/MarkdownEditor";
import { ErrorState, Loading } from "../../components/ui/States";
import { useAgents as useMachines } from "../../api/core";
import { ApiError, errorMessage } from "../../api/client";
import { useT } from "../../contexts/LanguageContext";
import { toast } from "../../hooks/useToast";
import { useRepos } from "../coding/api";
import { useAiAgents, useAssignAgent, type AiAgent } from "./api";
import AgentAvatar from "./AgentAvatar";
import { kindLabel } from "./logic";
import "./i18n";
import "./aiagents.css";

/** Agent 现在不能接任务的原因，能接时返回 undefined。 */
export function unavailableReason(a: Pick<AiAgent, "enabled" | "overBudget">) {
  if (!a.enabled) return "Disabled";
  if (a.overBudget) return "Over budget";
  return undefined;
}

/** 卡片页的“分配给 Agent”（B47）。 */
export default function AssignDialog({
  issueKey,
  agentId: initialAgentId,
  boardRepo,
  onBindRepo,
  onClose,
}: {
  issueKey: string;
  /** 打开时选中的 Agent */
  agentId?: number;
  /** B86：卡片所在看板绑定的仓库，CLI 类型默认用它 */
  boardRepo?: { fullName: string };
  /** 看板没绑定仓库时，“去绑定”打开绑定弹窗 */
  onBindRepo?: () => void;
  onClose: () => void;
}) {
  const t = useT();
  const navigate = useNavigate();
  const agents = useAiAgents();
  const repos = useRepos();
  const machines = useMachines();
  const assign = useAssignAgent();
  const usable = (agents.data ?? []).filter((a) => !unavailableReason(a));
  const [agentId, setAgentId] = useState(initialAgentId);
  // 指定的 Agent 不能接任务时不自动换人，让用户自己选
  const agent =
    agentId === undefined ? usable[0] : usable.find((a) => a.id === agentId);
  const requested = agents.data?.find((a) => a.id === agentId);
  const reason = requested && unavailableReason(requested);
  const cli = agent && agent.kind !== "builtin";
  const allowed = (repos.data ?? []).filter((r) =>
    agent?.repoIds.includes(r.id),
  );
  // "board" 表示用看板绑定的仓库（B86），否则是已登记仓库的 id
  const [repoChoice, setRepoChoice] = useState<number | "board" | undefined>();
  const useBoard =
    !!boardRepo && (repoChoice === "board" || repoChoice === undefined);
  const repo = useBoard
    ? undefined
    : (allowed.find((r) => r.id === repoChoice) ?? allowed[0]);
  const setRepoId = (id: number | undefined) => setRepoChoice(id);
  const [openPr, setOpenPr] = useState(true);
  const [base, setBase] = useState("");
  const [runner, setRunner] = useState("");
  const [note, setNote] = useState("");
  const [error, setError] = useState("");
  const coding = (machines.data ?? []).filter((m) =>
    m.capabilities.includes("coding"),
  );

  return (
    <Dialog open onClose={onClose} title={t("Assign to an agent")} wide>
      {agents.data && agentId !== undefined && !agent && (
        <p className="aiagent-assign-hint">
          {requested && reason && `${requested.name}：${t(reason)}。`}
          {t("Choose another agent.")}
        </p>
      )}
      {agents.isPending ? (
        <Loading />
      ) : agents.isError ? (
        <ErrorState error={agents.error} onRetry={() => agents.refetch()} />
      ) : usable.length === 0 ? (
        <p className="xc-muted">
          {t("No agent can take work now.")}{" "}
          <Link to="/coding?new=1">{t("New agent")}</Link>
        </p>
      ) : (
        <form
          className="aiagent-assign"
          onSubmit={async (e) => {
            e.preventDefault();
            if (!agent) return;
            setError("");
            try {
              const r = await assign.mutateAsync({
                agentId: agent.id,
                issueKey,
                repoId: cli && !useBoard ? repo?.id : undefined,
                openPr: cli ? openPr : undefined,
                baseBranch: cli && base.trim() ? base.trim() : undefined,
                runnerAgentId: cli && runner ? runner : undefined,
                note: note.trim() || undefined,
              });
              toast(t("The agent started"));
              onClose();
              if (r.taskId) navigate(`/coding/${r.taskId}`);
            } catch (err) {
              // B86：看板没绑定仓库时后端回 board_repo_missing
              setError(
                err instanceof ApiError && err.code === "board_repo_missing"
                  ? t("This board has no repository yet.")
                  : errorMessage(err),
              );
            }
          }}
        >
          <div className="xc-field">
            <span>{t("AI agent")}</span>
            <div className="aiagent-assign-list">
              {usable.map((a) => (
                <label key={a.id} className="elevation-mode">
                  <input
                    type="radio"
                    name="agent"
                    checked={agent?.id === a.id}
                    onChange={() => {
                      setAgentId(a.id);
                      setRepoId(undefined);
                    }}
                  />
                  <AgentAvatar agent={a} size={26} />
                  <span>
                    <strong>{a.name}</strong>
                    <small>
                      {t(kindLabel(a.kind))}
                      {a.runningTasks > 0
                        ? ` · ${t("Working")} ${a.runningTasks}`
                        : ""}
                    </small>
                  </span>
                </label>
              ))}
            </div>
          </div>
          {cli && (
            <>
              {!boardRepo && (
                <div className="aiagent-assign-hint">
                  <span>
                    {t("This board has no repository yet.")}
                    {t(
                      "Link one and the agent clones it, does the work and opens a pull request.",
                    )}
                  </span>
                  {onBindRepo && (
                    <button
                      type="button"
                      className="xc-btn small"
                      onClick={onBindRepo}
                    >
                      {t("Link a repository")}
                    </button>
                  )}
                </div>
              )}
              <label className="xc-field">
                <span>{t("Repository")}</span>
                <select
                  className="xc-select"
                  value={useBoard ? "board" : (repo?.id ?? "")}
                  onChange={(e) =>
                    setRepoChoice(
                      e.target.value === "board"
                        ? "board"
                        : Number(e.target.value),
                    )
                  }
                >
                  {boardRepo && (
                    <option value="board">
                      {boardRepo.fullName} · {t("Linked to this board")}
                    </option>
                  )}
                  {allowed.length === 0 && !boardRepo && (
                    <option value="">
                      {t("This agent may not change any repository")}
                    </option>
                  )}
                  {allowed.map((r) => (
                    <option key={r.id} value={r.id}>
                      {r.remoteRepo ?? r.name} · {r.agentName}
                    </option>
                  ))}
                </select>
              </label>
              <label className="xc-check">
                <input
                  type="checkbox"
                  checked={openPr}
                  onChange={(e) => setOpenPr(e.target.checked)}
                />
                {t("Open a pull request when done")}
              </label>
              <div className="aiagent-form-row">
                <label className="xc-field">
                  <span>{t("Base branch")}</span>
                  <input
                    className="xc-input xc-mono"
                    value={base}
                    placeholder={repo?.defaultBranch || "main"}
                    onChange={(e) => setBase(e.target.value)}
                  />
                </label>
                <label className="xc-field">
                  <span>{t("Machine")}</span>
                  <select
                    className="xc-select"
                    value={runner}
                    onChange={(e) => setRunner(e.target.value)}
                  >
                    <option value="">
                      {agent?.runnerName
                        ? `${t("The agent's default")} (${agent.runnerName})`
                        : t("The repository's machine")}
                    </option>
                    {(useBoard || repo?.connectionId != null) &&
                      coding.map((m) => (
                        <option key={m.id} value={m.id}>
                          {m.name}
                        </option>
                      ))}
                  </select>
                </label>
              </div>
            </>
          )}
          <div className="xc-field">
            <span>{t("Extra notes")}</span>
            <MarkdownEditor
              polish="task"
              label={t("Extra notes")}
              value={note}
              onChange={setNote}
              minRows={3}
              placeholder={t(
                "Optional. The card's title, description, open checklist items and recent comments are sent anyway.",
              )}
            />
          </div>
          {error && <p className="xc-error-text">{error}</p>}
          <div className="xc-dialog-actions">
            <button type="button" className="xc-btn" onClick={onClose}>
              {t("Cancel")}
            </button>
            <button
              type="submit"
              className="xc-btn primary"
              disabled={
                !agent || (cli && !repo && !useBoard) || assign.isPending
              }
            >
              {t("Assign")}
            </button>
          </div>
        </form>
      )}
    </Dialog>
  );
}
