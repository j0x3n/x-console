import { useRef, useState, type ClipboardEvent } from "react";
import { FileText, Loader2, Paperclip, X } from "lucide-react";
import { errorMessage } from "../../../api/client";
import { useT } from "../../../contexts/LanguageContext";
import { toast } from "../../../hooks/useToast";
import { attachmentUrl, uploadAttachment, type AiAttachment } from "../api";

/*
 * B39：发消息时带的附件。面板对话和服务器 Agent 会话共用（B270）。
 * 图片和文本文件先上传，发消息时带上 id。
 */

const ACCEPT =
  "image/png,image/jpeg,image/webp,image/gif,text/*,.md,.json,.yaml,.yml,.toml,.csv,.log,.go,.ts,.tsx,.js,.jsx,.py,.sh,.sql,.java,.rs,.c,.h,.cpp,.css,.html,.xml,.ini,.conf";

export function useAttachments() {
  const t = useT();
  const [items, setItems] = useState<AiAttachment[]>([]);
  const [uploading, setUploading] = useState(0);

  const add = (files: File[]) => {
    const room = 10 - items.length - uploading;
    if (files.length > room)
      toast({ message: t("Up to 10 attachments per message"), tone: "error" });
    for (const file of files.slice(0, Math.max(room, 0))) {
      setUploading((n) => n + 1);
      uploadAttachment(file)
        .then((a) => setItems((list) => [...list, a]))
        .catch((err) => toast({ message: errorMessage(err), tone: "error" }))
        .finally(() => setUploading((n) => n - 1));
    }
  };

  return {
    items,
    uploading,
    add,
    remove: (id: number) => setItems((list) => list.filter((x) => x.id !== id)),
    clear: () => setItems([]),
    /** 粘贴文件时上传，粘贴文字照旧进输入框。 */
    onPaste: (e: ClipboardEvent) => {
      const files = Array.from(e.clipboardData.files);
      if (!files.length) return;
      e.preventDefault();
      add(files);
    },
  };
}

type Attachments = ReturnType<typeof useAttachments>;

export function AttachmentChips({ attachments }: { attachments: Attachments }) {
  const t = useT();
  const { items, uploading, remove } = attachments;
  if (!items.length && !uploading) return null;
  return (
    <div className="ai-pending-attachments">
      {items.map((a) => (
        <span key={a.id} className="ai-attach-chip" title={a.name}>
          {a.kind === "image" ? (
            <img src={attachmentUrl(a.id)} alt="" />
          ) : (
            <FileText size={13} />
          )}
          <span>{a.name}</span>
          <button
            type="button"
            className="ai-attach-remove"
            aria-label={`${t("Remove attachment")} ${a.name}`}
            onClick={() => remove(a.id)}
          >
            <X size={12} />
          </button>
        </span>
      ))}
      {uploading > 0 && (
        <span className="ai-attach-chip" role="status">
          <Loader2 size={13} className="ai-spin" />
          <span>{t("Uploading…")}</span>
        </span>
      )}
    </div>
  );
}

export function AttachButton({
  attachments,
  disabled,
}: {
  attachments: Attachments;
  disabled?: boolean;
}) {
  const t = useT();
  const fileRef = useRef<HTMLInputElement>(null);
  return (
    <>
      <input
        ref={fileRef}
        type="file"
        multiple
        hidden
        accept={ACCEPT}
        onChange={(e) => {
          attachments.add(Array.from(e.target.files ?? []));
          e.target.value = "";
        }}
      />
      <button
        type="button"
        className="ai-attach-btn"
        title={t("Attach images or text files")}
        aria-label={t("Attach images or text files")}
        disabled={disabled}
        onClick={() => fileRef.current?.click()}
      >
        <Paperclip size={15} />
      </button>
    </>
  );
}
