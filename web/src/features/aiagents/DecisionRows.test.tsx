// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";

const sent = vi.hoisted(() => ({ calls: [] as unknown[] }));
vi.mock("./api", () => ({
  useAnswerDecision: () => ({
    isPending: false,
    mutate: (body: unknown) => sent.calls.push(body),
  }),
}));

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { DecisionRow } from "./DecisionRows";

const decision = {
  id: "run:1:2",
  kind: "permission" as const,
  title: "确认操作：hosts.exec",
  createdAt: "2026-12-26T08:00:00Z",
};

afterEach(() => {
  cleanup();
  sent.calls.length = 0;
  vi.restoreAllMocks();
});

// B268：卡片任务的确认请求里可以选“以后都允许这个 Agent”。
describe("DecisionRow", () => {
  it("approves and allows the agent from then on", async () => {
    vi.spyOn(window, "confirm").mockReturnValue(true);
    render(
      <MemoryRouter>
        <DecisionRow decision={{ ...decision, canAlwaysAllow: true }} />
      </MemoryRouter>,
    );
    fireEvent.click(
      screen.getByRole("button", { name: "以后都允许这个 Agent" }),
    );
    await vi.waitFor(() =>
      expect(sent.calls).toEqual([
        { id: "run:1:2", approve: true, always: true },
      ]),
    );
  });

  it("does not offer it for other requests", () => {
    render(
      <MemoryRouter>
        <DecisionRow decision={decision} />
      </MemoryRouter>,
    );
    expect(
      screen.queryByRole("button", { name: "以后都允许这个 Agent" }),
    ).toBeNull();
  });
});
