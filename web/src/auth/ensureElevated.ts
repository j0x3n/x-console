import { ApiError, unwrap } from "../api/client";
import { coreApi } from "../api/core";

/**
 * 开终端、接管网页这类 WebSocket 操作前先问一次能不能做高危操作。浏览器看不到
 * 握手的 403，没通过就抛 elevation_required，交给 withElevation 弹验证码框。
 * 要不要验证由服务端按当前的验证方式决定。
 */
export async function ensureElevated(): Promise<void> {
  const status = await unwrap(coreApi.GET("/auth/status"));
  if (!status.elevated) {
    throw new ApiError(403, "elevation_required", "需要再次验证");
  }
}
