import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from "react";
import { Link, useLocation } from "react-router";
import { ArrowUp, ShieldAlert, ShieldCheck, Square } from "lucide-react";
import { useQueryClient } from "@tanstack/react-query";
import { errorMessage } from "../../../api/client";
import { ErrorState, Loading } from "../../../components/ui/States";
import { confirmAction } from "../../../components/ui/ConfirmDialog";
import { useT } from "../../../contexts/LanguageContext";
import { toast } from "../../../hooks/useToast";
import {
  aiKeys,
  useConversation,
  useModelSettings,
  useSendMessage,
  useSetPermission,
  useStopReply,
  useTools,
  type ChatSettings,
  type HostAgentPermission,
  type PageContext,
} from "../api";
import { buildTimeline, HOST_PERMISSIONS, HOST_TOOLS } from "../logic";
import { useAssistant } from "../store";
import AiMark from "./AiMark";
import { AttachButton, AttachmentChips, useAttachments } from "./attachments";
import ChatControls from "./ChatControls";
import Picker from "./Picker";
import Timeline from "./Timeline";
import { useDraft } from "../../../hooks/useDraft";

function pageContext(pathname: string): PageContext {
  const h1 = document.querySelector("#main .xc-page-title h1, #main h1");
  return { path: pathname, title: h1?.textContent?.trim() ?? "" };
}

/**
 * B183：AI 窗口右边的一个对话。面板对话和服务器 Agent 会话共用：
 * 服务器会话没有附件、页面信息和模型设置，换成服务器 Agent 的权限。
 * conversationId 为空时是新的面板对话。
 */
export default function ConversationView({
  conversationId,
  noKey,
}: {
  conversationId: number | null;
  /** 还没选 Agent 模型 */
  noKey: boolean;
}) {
  const t = useT();
  const location = useLocation();
  const qc = useQueryClient();
  const setConversation = useAssistant((s) => s.setConversation);
  const streaming = useAssistant((s) =>
    conversationId ? s.streaming[conversationId] : undefined,
  );
  const liveError = useAssistant((s) =>
    conversationId ? s.errors[conversationId] : undefined,
  );
  const models = useModelSettings();
  const tools = useTools();
  const detail = useConversation(conversationId);
  const send = useSendMessage();
  const stop = useStopReply();
  const setHostPermission = useSetPermission();
  const current = detail.data?.conversation;
  const host = !!current?.hostId;

  // B60：这个对话的权限、模型和思考程度。还没有对话时先记在这里。
  const [draft, setDraft] = useState<ChatSettings | null>(null);
  const chat: ChatSettings =
    conversationId && current
      ? {
          permission: current.panelPermission ?? "manual",
          model: current.model ?? "",
          effort: current.effort ?? "",
        }
      : (draft ?? {
          permission: models.data?.defaultPermission ?? "manual",
          model: "",
          effort: "",
        });

  // B249：写了一半的话关掉面板再打开还在
  const [text, setText] = useDraft(`ai.chat.${conversationId ?? "new"}`);
  const attachments = useAttachments();
  const bodyRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLTextAreaElement>(null);

  // 当前对话被删了或不存在时，回到新对话。
  useEffect(() => {
    if (detail.isError) setConversation(null);
  }, [detail.isError]);

  const running = !!detail.data?.running || send.isPending;
  const hostTools = useMemo(
    () => HOST_TOOLS.map((tool) => ({ ...tool, title: t(tool.title) })),
    [t],
  );
  const items = useMemo(
    () =>
      detail.data
        ? buildTimeline(
            detail.data.messages,
            detail.data.pendingActions,
            host ? hostTools : (tools.data ?? []),
            { running, streaming },
          )
        : [],
    [detail.data, tools.data, hostTools, host, running, streaming],
  );

  // 有新内容时滚到底。
  useEffect(() => {
    const el = bodyRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [items.length, streaming, conversationId]);

  useEffect(() => {
    inputRef.current?.focus();
  }, [conversationId]);

  const submit = (e?: FormEvent) => {
    e?.preventDefault();
    const value = text.trim();
    if (
      (!value && !attachments.items.length) ||
      running ||
      attachments.uploading
    )
      return;
    send.mutate(
      host
        ? { conversationId, text: value }
        : {
            conversationId,
            text: value || t("Please look at the attachments."),
            context: pageContext(location.pathname),
            attachmentIds: attachments.items.map((a) => a.id),
            // 默认值还没读到时不带权限，免得把兜底值记成默认权限。
            settings: conversationId
              ? undefined
              : (draft ?? (models.data ? chat : undefined)),
          },
      {
        onSuccess: (id) => {
          setText("");
          attachments.clear();
          setDraft(null);
          if (id !== conversationId) setConversation(id);
          qc.invalidateQueries({ queryKey: aiKeys.sessions });
        },
      },
    );
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // 输入法选字时的回车不发送。
    if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      submit();
    }
  };

  const changeHostMode = async (next: HostAgentPermission) => {
    if (!conversationId || next === current?.permission) return;
    // 默认已经是全部自动时不用再确认一次（B268）。
    if (
      next === "all_auto" &&
      models.data?.defaultHostPermission !== "all_auto" &&
      !(await confirmAction({
        title: t("Run everything without asking?"),
        description: t("Dangerous commands still need your confirmation."),
        confirmLabel: t("Run everything"),
      }))
    )
      return;
    setHostPermission.mutate(
      { id: conversationId, mode: next },
      {
        onError: (err) => toast({ message: errorMessage(err), tone: "error" }),
      },
    );
  };

  const waiting = items.some(
    (i) => i.kind === "action" && i.status === "waiting",
  );

  return (
    <>
      <div className="ai-body" ref={bodyRef} aria-live="polite">
        {noKey && !host ? (
          <div className="ai-empty">
            <AiMark size={22} tile />
            <strong>还没有选 Agent 模型</strong>
            <p>
              去 <Link to="/settings/assistant">设置 → AI</Link>{" "}
              添加供应商，再选一个 Agent 模型就能用了。
            </p>
          </div>
        ) : conversationId && detail.isPending ? (
          <Loading />
        ) : detail.isError ? (
          <ErrorState error={detail.error} onRetry={() => detail.refetch()} />
        ) : items.length === 0 && !running ? (
          <div className="ai-empty">
            <AiMark size={22} tile />
            <strong>有什么要我做的？</strong>
            <p>
              我能查看和修改笔记、提醒、项目、习惯、云盘，也能看服务器状态。
            </p>
          </div>
        ) : (
          <>
            <Timeline items={items} />
            {running && !streaming && !waiting && (
              <div className="ai-thinking" role="status">
                <span />
                <span />
                <span />
              </div>
            )}
          </>
        )}
        {(liveError || send.isError) && (
          <p className="xc-error-text ai-error">
            {liveError ?? errorMessage(send.error)}
          </p>
        )}
      </div>

      <form className="ai-input" onSubmit={submit}>
        <AttachmentChips attachments={attachments} />
        <textarea
          ref={inputRef}
          rows={1}
          value={text}
          placeholder={t(
            host
              ? "Tell the Agent what to do on this machine"
              : "Ask or tell me what to do",
          )}
          aria-label={t("Message")}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={onKeyDown}
          onPaste={host ? undefined : attachments.onPaste}
        />
        <div className="ai-composer-bar">
          {!host && <AttachButton attachments={attachments} />}
          <div className="ai-chips">
            {host ? (
              <Picker
                label={t("Permission")}
                icon={
                  current?.permission === "all_auto" ? (
                    <ShieldAlert size={13} />
                  ) : (
                    <ShieldCheck size={13} />
                  )
                }
                tone={current?.permission === "all_auto" ? "warn" : undefined}
                value={current?.permission ?? "confirm"}
                disabled={setHostPermission.isPending}
                options={HOST_PERMISSIONS.map((p) => ({
                  value: p.value,
                  label: t(p.label),
                }))}
                onChange={(v) => void changeHostMode(v as HostAgentPermission)}
              />
            ) : (
              !noKey && (
                <ChatControls
                  conversationId={conversationId}
                  value={chat}
                  defaultModel={models.data?.agent?.model ?? ""}
                  onDraft={setDraft}
                />
              )
            )}
          </div>
          {running && conversationId ? (
            <button
              type="button"
              className="ai-send stop"
              title={t("Stop")}
              aria-label={t("Stop")}
              onClick={() => stop.mutate(conversationId)}
            >
              <Square size={12} fill="currentColor" />
            </button>
          ) : (
            <button
              className="ai-send"
              title={t("Send")}
              aria-label={t("Send")}
              disabled={
                (!text.trim() && !attachments.items.length) ||
                attachments.uploading > 0
              }
            >
              <ArrowUp size={16} />
            </button>
          )}
        </div>
      </form>
    </>
  );
}
