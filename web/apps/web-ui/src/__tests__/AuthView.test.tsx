import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { SDKError, TransportError, type ConnectCredentials, type SessionInfo } from "@half-pi/face-web-sdk";
import { StrictMode } from "react";
import { expect, test, vi } from "vitest";
import { App } from "../App";
import { CREDENTIALS_STORAGE_KEY, LAST_HINT_STORAGE_KEY, saveCredentials } from "../sdk/credentialStorage";
import { deferred, phaseOnline, sdkFixture } from "./fixture";

const remote = "https://mind.example:15707";
const saved: ConnectCredentials = { serverUrl: remote, label: "desk", token: "secret-token", applicationKey: "secret-key" };
const hint = { serverUrl: saved.serverUrl, label: saved.label };
const navigation = { name: "对话导航" };

const serverInput = () => screen.getByRole("textbox", { name: /Mind 服务地址/ });
const labelInput = () => screen.getByRole("textbox", { name: /标签/ });
const tokenInput = () => screen.getByLabelText("Token", { selector: "input" });
const keyInput = () => screen.getByLabelText("应用密钥", { selector: "input" });
const rememberCheckbox = () => screen.getByRole("checkbox", { name: "在此浏览器记住凭据" });

async function logIn(user: ReturnType<typeof userEvent.setup>, serverUrl?: string) {
  if (serverUrl) {
    await user.clear(serverInput());
    await user.type(serverInput(), serverUrl);
  }
  await user.clear(labelInput());
  await user.type(labelInput(), saved.label);
  await user.type(tokenInput(), saved.token);
  await user.type(keyInput(), saved.applicationKey);
  await user.click(screen.getByRole("button", { name: "登录" }));
}

function expectPrefilledLogin() {
  expect(serverInput()).toHaveValue(hint.serverUrl);
  expect(labelInput()).toHaveValue(hint.label);
  expect(tokenInput()).toHaveValue("");
  expect(keyInput()).toHaveValue("");
}

function expectOnlyLoginHint() {
  expect(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)).toBeNull();
  expect(JSON.parse(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)!)).toEqual(hint);
  expect(window.localStorage).toHaveLength(1);
}

test("默认记住凭据，重新打开时自动连接一次并进入工作台", async () => {
  const user = userEvent.setup();
  const { sdk, connect } = sdkFixture();
  const initialUrl = window.location.href;
  const first = render(<App sdk={sdk} />);
  expect(serverInput()).toHaveValue(window.location.origin);
  expect(rememberCheckbox()).toBeChecked();
  expect(rememberCheckbox()).toHaveAccessibleDescription(/公共设备请取消勾选/);
  expect(connect).not.toHaveBeenCalled();

  await logIn(user, remote);
  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expect(await screen.findByRole("complementary", navigation)).toBeInTheDocument();
  expect(JSON.parse(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)!)).toEqual(saved);
  expect(JSON.parse(window.localStorage.getItem(LAST_HINT_STORAGE_KEY)!)).toEqual(hint);
  expect(window.sessionStorage).toHaveLength(0);
  expect(window.location.href).toBe(initialUrl);

  first.unmount();
  const reopened = sdkFixture();
  render(<StrictMode><App sdk={reopened.sdk} /></StrictMode>);
  expect(await screen.findByRole("complementary", navigation)).toBeInTheDocument();
  expect(reopened.connect).toHaveBeenCalledExactlyOnceWith(saved);
  expect(reopened.sdk.disconnect).not.toHaveBeenCalled();
  expect(window.sessionStorage).toHaveLength(0);
  expect(window.location.href).toBe(initialUrl);
});

test("取消记住后登录会清除已有凭据和提示，重新打开时不自动连接", async () => {
  const user = userEvent.setup();
  const { sdk, connect } = sdkFixture();
  saveCredentials(saved);
  connect.mockRejectedValueOnce(new TransportError("upstream_unavailable"));
  const first = render(<App sdk={sdk} />);
  await screen.findByRole("alert");
  await user.click(rememberCheckbox());
  expect(rememberCheckbox()).not.toBeChecked();

  await logIn(user);
  expect(connect).toHaveBeenCalledTimes(2);
  expect(await screen.findByRole("complementary", navigation)).toBeInTheDocument();
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);

  first.unmount();
  const reopened = sdkFixture();
  render(<App sdk={reopened.sdk} />);
  expect(screen.getByRole("heading", { name: "登录工作台" })).toBeInTheDocument();
  expect(serverInput()).toHaveValue(window.location.origin);
  expect(labelInput()).toHaveValue("");
  expect(reopened.connect).not.toHaveBeenCalled();
});

test("退出登录在断开连接前删除已保存凭据，并保留地址和标签", async () => {
  const user = userEvent.setup();
  const { sdk, connect, patch } = sdkFixture(phaseOnline);
  saveCredentials(saved);
  let cachedAtDisconnect: string | null | undefined;
  vi.mocked(sdk.disconnect).mockImplementationOnce(async () => {
    cachedAtDisconnect = window.localStorage.getItem(CREDENTIALS_STORAGE_KEY);
    patch({ authenticated: false });
  });
  render(<App sdk={sdk} />);

  await user.click(screen.getByRole("button", { name: "退出登录" }));
  expect(sdk.disconnect).toHaveBeenCalledTimes(1);
  expect(cachedAtDisconnect).toBeNull();
  expectOnlyLoginHint();
  expectPrefilledLogin();
  expect(connect).not.toHaveBeenCalled();
});

test("手动提交立即清空秘密输入，退出登录后迟到的成功结果不会保存凭据", async () => {
  const user = userEvent.setup();
  const { sdk, connect, patch } = sdkFixture();
  const pending = deferred<SessionInfo>();
  connect.mockImplementationOnce(() => pending.promise);
  render(<App sdk={sdk} />);

  await logIn(user, remote);
  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expectPrefilledLogin();
  expect(screen.getByRole("button", { name: "正在登录…" })).toBeDisabled();
  expect(window.localStorage).toHaveLength(0);

  act(() => patch({ ...phaseOnline, serverUrl: remote }));
  await user.click(await screen.findByRole("button", { name: "退出登录" }));
  expect(screen.getByRole("heading", { name: "登录工作台" })).toBeInTheDocument();

  await act(async () => pending.resolve({
    authenticated: true, serverUrl: remote, label: saved.label, upstreamGeneration: 1, leaseEpoch: 0,
  }));
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);
  expect(connect).toHaveBeenCalledTimes(1);
});

test.each([
  ["unauthorized", "登录已失效或未获授权"],
  ["principal_changed", "登录身份已变更"],
] as const)("在线会话收到 %s 即同步清除已保存凭据", async (code, message) => {
  const { sdk, connect, patch } = sdkFixture(phaseOnline);
  saveCredentials(saved);
  render(<App sdk={sdk} />);
  expect(screen.getByRole("complementary", navigation)).toBeInTheDocument();

  act(() => {
    patch({ authenticated: false, notice: { code } });
    expectOnlyLoginHint();
  });
  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expectPrefilledLogin();
  expect(connect).not.toHaveBeenCalled();
});

test("自动连接期间禁用表单，取消后忽略迟到的结果并允许手动登录", async () => {
  const user = userEvent.setup();
  const { sdk, connect } = sdkFixture();
  const pending = deferred<SessionInfo>();
  saveCredentials(saved);
  connect.mockImplementationOnce(() => pending.promise);
  render(<StrictMode><App sdk={sdk} /></StrictMode>);

  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expect(screen.getByRole("status")).toHaveTextContent("正在使用已保存凭据连接…");
  expectPrefilledLogin();
  expect(tokenInput()).toHaveAttribute("placeholder", "已使用保存的凭据");
  expect(keyInput()).toHaveAttribute("placeholder", "已使用保存的凭据");
  const fields = [serverInput, labelInput, tokenInput, keyInput, rememberCheckbox];
  const visibilityButtons = ["显示Token", "显示应用密钥"];
  for (const field of fields) expect(field()).toBeDisabled();
  for (const name of visibilityButtons) expect(screen.getByRole("button", { name })).toBeDisabled();
  expect(screen.getByRole("button", { name: /登录/ })).toBeDisabled();

  await user.click(screen.getByRole("button", { name: "取消并清除已保存凭据" }));
  expectOnlyLoginHint();
  expect(sdk.disconnect).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("status")).not.toBeInTheDocument();
  for (const field of fields) expect(field()).toBeEnabled();
  expect(screen.getByRole("button", { name: "登录" })).toBeEnabled();

  await act(async () => pending.reject(new TransportError("upstream_unavailable")));
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "重试连接" })).not.toBeInTheDocument();
  expectPrefilledLogin();
  await logIn(user);
  expect(await screen.findByRole("complementary", navigation)).toBeInTheDocument();
  expect(connect).toHaveBeenCalledTimes(2);
});

test.each([
  ["unauthorized", "登录已失效或未获授权"],
  ["principal_changed", "登录身份已变更"],
] as const)("自动连接收到 %s 时删除已保存凭据并返回登录表单", async (code, message) => {
  const { sdk, connect, patch } = sdkFixture();
  saveCredentials(saved);
  connect.mockImplementationOnce(async () => {
    if (code === "unauthorized") throw new TransportError(code, 401);
    patch({ notice: { code } });
    throw new SDKError("disconnected");
  });
  render(<App sdk={sdk} />);

  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expectOnlyLoginHint();
  expectPrefilledLogin();
  expect(screen.queryByRole("button", { name: "重试连接" })).not.toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "清除已保存凭据" })).not.toBeInTheDocument();
});

test.each([
  ["upstream_unavailable", "无法连接 Mind", "重试连接"],
  ["client_occupied", "该凭据正在另一客户端使用", "清除已保存凭据"],
] as const)("自动连接遇到 %s 时保留凭据并可选择%s", async (code, message, action) => {
  const user = userEvent.setup();
  const { sdk, connect, patch } = sdkFixture();
  saveCredentials(saved);
  connect.mockImplementationOnce(async () => {
    patch({ notice: { code } });
    throw new TransportError(code);
  });
  render(<App sdk={sdk} />);

  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expect(JSON.parse(window.localStorage.getItem(CREDENTIALS_STORAGE_KEY)!)).toEqual(saved);
  expectPrefilledLogin();
  expect(screen.getByRole("button", { name: "重试连接" })).toBeEnabled();
  expect(screen.getByRole("button", { name: "清除已保存凭据" })).toBeEnabled();

  await user.click(screen.getByRole("button", { name: action }));
  if (action === "重试连接") {
    expect(await screen.findByRole("complementary", navigation)).toBeInTheDocument();
    expect(connect.mock.calls).toEqual([[saved], [saved]]);
  } else {
    expectOnlyLoginHint();
    expectPrefilledLogin();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "重试连接" })).not.toBeInTheDocument();
    expect(connect).toHaveBeenCalledTimes(1);
  }
});

test.each([
  ["client_occupied", "该凭据正在另一客户端使用"],
  ["unauthorized", "登录已失效或未获授权"],
  ["upstream_unavailable", "无法连接 Mind"],
] as const)("手动登录收到 %s 时显示中文错误、清空秘密输入且不保存凭据", async (code, message) => {
  const user = userEvent.setup();
  const { sdk, connect } = sdkFixture();
  connect.mockRejectedValueOnce(new TransportError(code));
  render(<App sdk={sdk} />);

  await logIn(user, remote);
  expect(connect).toHaveBeenCalledExactlyOnceWith(saved);
  expect(await screen.findByRole("alert")).toHaveTextContent(message);
  expectPrefilledLogin();
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);
});
