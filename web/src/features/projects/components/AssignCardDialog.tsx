import { useState } from "react";
import { createPortal } from "react-dom";
import AssignDialog from "../../aiagents/AssignDialog";
import { useBoards, type Issue } from "../api";
import BindRepoDialog from "./BindRepoDialog";

/**
 * 一张卡片的“分配给 Agent”，包括看板还没绑定仓库时的绑定弹窗。
 * 看板右键菜单和卡片详情都用它。
 */
export default function AssignCardDialog({
  issue,
  agentId,
  onClose,
}: {
  issue: Pick<Issue, "key" | "projectId" | "boardId">;
  /** 打开时选中的 Agent */
  agentId?: number;
  onClose: () => void;
}) {
  const boards = useBoards(issue.projectId);
  const [binding, setBinding] = useState(false);
  const board =
    boards.data?.find((b) => b.id === issue.boardId) ?? boards.data?.[0];
  // 挂到 body 上：抽屉顶栏里给按钮写的样式会改掉弹窗里的按钮。
  return createPortal(
    binding && board ? (
      <BindRepoDialog board={board} onClose={onClose} />
    ) : (
      <AssignDialog
        issueKey={issue.key}
        agentId={agentId}
        boardRepo={board?.repo}
        onBindRepo={board ? () => setBinding(true) : undefined}
        onClose={onClose}
      />
    ),
    document.body,
  );
}
