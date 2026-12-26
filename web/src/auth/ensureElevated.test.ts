import { beforeEach, describe, expect, it, vi } from "vitest";

const status = vi.hoisted(() => ({ body: {} as Record<string, unknown> }));
vi.mock("../api/core", () => ({
  coreApi: {
    GET: async () => ({
      data: status.body,
      response: new Response(null, { status: 200 }),
    }),
  },
}));

import { ensureElevated } from "./ensureElevated";

// B268：要不要弹验证码框只看服务端的 elevated，三种验证方式都一样。
describe("ensureElevated", () => {
  beforeEach(() => {
    status.body = { setupRequired: false, authenticated: true };
  });

  it.each([
    ["关闭验证", undefined],
    ["每次登录一次", "2020-01-01T00:00:00Z"],
    ["30 分钟一次", "2020-01-01T00:00:00Z"],
  ])("%s：服务端认可时不弹框", async (_mode, elevatedUntil) => {
    status.body = { ...status.body, elevated: true, elevatedUntil };
    await expect(ensureElevated()).resolves.toBeUndefined();
  });

  it.each(["每次登录一次", "30 分钟一次"])("%s：没有验证过时弹框", async () => {
    status.body = { ...status.body, elevated: false };
    await expect(ensureElevated()).rejects.toMatchObject({
      code: "elevation_required",
    });
  });
});
