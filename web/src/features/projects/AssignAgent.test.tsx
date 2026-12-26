// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";

// openapi-fetch 在建客户端时就取走 fetch，所以要在 import 组件之前替换。
const api = vi.hoisted(() => {
  const calls: { method: string; path: string; body: unknown }[] = [];
  const state = {
    members: [] as { kind: "me" | "agent"; id: string }[],
    agents: [] as object[],
  };
  const NativeRequest = globalThis.Request;
  globalThis.Request = class extends NativeRequest {
    constructor(input: RequestInfo | URL, init?: RequestInit) {
      super(
        typeof input === "string" && input.startsWith("/")
          ? `http://localhost${input}`
          : input,
        init,
      );
    }
  } as typeof Request;
  const now = "2026-09-01T00:00:00Z";
  const board = {
    id: 1,
    projectId: 1,
    name: "开发进程",
    icon: "",
    position: 1,
    starred: false,
    createdAt: now,
    updatedAt: now,
    lists: [
      {
        id: 102,
        boardId: 1,
        name: "待办",
        position: 1,
        status: "todo",
        color: "",
        wipLimit: 0,
        collapsed: false,
        cardCount: 1,
      },
    ],
  };
  const issue = () => ({
    id: 1,
    boardId: 1,
    listId: 102,
    key: "XC-1",
    projectId: 1,
    projectKey: "XC",
    number: 1,
    title: "Issue 1",
    description: "",
    status: "todo",
    priority: 0,
    sortOrder: 1,
    labels: [],
    members: state.members,
    externalSource: "",
    externalId: "",
    createdAt: now,
    updatedAt: now,
  });
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const req = input as Request;
    const path = new URL(req.url).pathname.replace("/api/v1", "");
    const text = req.method === "GET" ? "" : await req.text();
    const body = text ? JSON.parse(text) : undefined;
    calls.push({ method: req.method, path, body });
    const json = (data: unknown) =>
      new Response(JSON.stringify(data), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    if (path === "/projects")
      return json([{ id: 1, key: "XC", name: "X Console", color: "" }]);
    if (path === "/projects/1/boards") return json([board]);
    if (path === "/issues") return json({ items: [issue()] });
    if (path === "/issues/XC-1") return json(issue());
    if (path === "/issues/XC-1/members") {
      state.members = (body as { members: typeof state.members }).members;
      return json(issue());
    }
    if (path === "/ai-agents") return json(state.agents);
    if (path === "/boards/starred" || path.startsWith("/projects/1/"))
      return json([]);
    if (/\/(comments|links|activity|repos|agents|checklists)$/.test(path))
      return json([]);
    return json({});
  }) as typeof fetch;
  return { calls, state };
});

import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryRouter, RouterProvider } from "react-router";
import AssignDialog from "../aiagents/AssignDialog";
import { routes } from "./routes";

const agent = (id: number, name: string, over: object = {}) => ({
  id,
  name,
  kind: "builtin",
  avatar: "",
  color: "",
  enabled: true,
  overBudget: false,
  runningTasks: 0,
  repoIds: [],
  ...over,
});

function renderWithRouter(path: string, table = routes) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const router = createMemoryRouter(table, { initialEntries: [path] });
  render(
    <QueryClientProvider client={qc}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

async function openAssignMenu() {
  const card = (await screen.findByText("Issue 1")).closest("article")!;
  fireEvent.contextMenu(card);
  fireEvent.click(screen.getByRole("menuitem", { name: "分配" }));
  return screen.getByRole("menu");
}

const radio = (name: string) =>
  screen.getByRole("radio", {
    name: new RegExp(name),
  }) as HTMLInputElement;
const memberWrites = () =>
  api.calls.filter((c) => c.path === "/issues/XC-1/members");

afterEach(() => {
  cleanup();
  api.calls.length = 0;
  api.state.members = [];
  api.state.agents = [];
});

describe("右键分配（B271）", () => {
  it("点 Agent 打开分配弹窗并选中它，不改成员", async () => {
    api.state.agents = [agent(1, "甲"), agent(2, "乙")];
    renderWithRouter("/projects/XC");
    const menu = await openAssignMenu();
    expect(
      within(menu).queryByRole("menuitem", { name: "新建 Agent" }),
    ).toBeNull();
    fireEvent.click(await within(menu).findByRole("menuitem", { name: "乙" }));
    await screen.findByRole("dialog", { name: "分配给 Agent" });
    expect(radio("乙").checked).toBe(true);
    expect(radio("甲").checked).toBe(false);
    expect(memberWrites()).toHaveLength(0);
  });

  it("点“我”仍然是切换成员", async () => {
    renderWithRouter("/projects/XC");
    const menu = await openAssignMenu();
    fireEvent.click(within(menu).getByRole("menuitemcheckbox", { name: "我" }));
    await waitFor(() =>
      expect(memberWrites().at(-1)?.body).toEqual({
        members: [{ kind: "me", id: "" }],
      }),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("已经是成员的 Agent 可以移除", async () => {
    api.state.agents = [agent(1, "甲")];
    api.state.members = [{ kind: "agent", id: "1" }];
    renderWithRouter("/projects/XC");
    const menu = await openAssignMenu();
    fireEvent.click(
      await within(menu).findByRole("menuitem", { name: "从卡片上去掉：甲" }),
    );
    await waitFor(() =>
      expect(memberWrites().at(-1)?.body).toEqual({ members: [] }),
    );
  });

  it("停用和超预算的 Agent 显示原因，没有可用的给出新建", async () => {
    api.state.agents = [
      agent(1, "甲", { enabled: false }),
      agent(2, "乙", { overBudget: true }),
    ];
    const router = renderWithRouter("/projects/XC", [
      ...routes,
      { path: "coding", element: <p /> },
    ]);
    const menu = await openAssignMenu();
    const off = (await within(menu).findByRole("menuitem", {
      name: /甲.*已停用/,
    })) as HTMLButtonElement;
    expect(off.disabled).toBe(true);
    expect(
      (
        within(menu).getByRole("menuitem", {
          name: /乙.*超出预算/,
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true);
    fireEvent.click(within(menu).getByRole("menuitem", { name: "新建 Agent" }));
    expect(router.state.location.pathname).toBe("/coding");
  });

  it("看板上打开的弹窗可以绑定仓库", async () => {
    api.state.agents = [agent(1, "甲", { kind: "codex" })];
    renderWithRouter("/projects/XC");
    const menu = await openAssignMenu();
    fireEvent.click(await within(menu).findByRole("menuitem", { name: "甲" }));
    fireEvent.click(await screen.findByRole("button", { name: "绑定仓库" }));
    expect(
      await screen.findByRole("dialog", { name: "绑定仓库" }),
    ).toBeTruthy();
    expect(screen.queryByRole("dialog", { name: "分配给 Agent" })).toBeNull();
  });
});

describe("分配弹窗指定的 Agent 不能接任务", () => {
  it("说明原因，不自动换成别的 Agent", async () => {
    api.state.agents = [agent(1, "甲"), agent(2, "乙", { overBudget: true })];
    renderWithRouter("/", [
      {
        path: "/",
        element: (
          <AssignDialog issueKey="XC-1" agentId={2} onClose={() => {}} />
        ),
      },
    ]);
    expect(
      await screen.findByText("乙：超出预算。请选择其他 Agent。"),
    ).toBeTruthy();
    expect(radio("甲").checked).toBe(false);
    const submit = screen.getByRole("button", {
      name: "分配",
    }) as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    fireEvent.click(radio("甲"));
    expect(submit.disabled).toBe(false);
  });
});
