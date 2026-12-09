import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TransportError } from "@half-pi/face-web-sdk";
import { expect, test } from "vitest";
import { App } from "../App";
import { sdkFixture } from "./fixture";

async function logIn(serverUrl?: string) {
  const user = userEvent.setup();
  if (serverUrl) {
    const server = screen.getByRole("textbox", { name: /Mind 服务地址/ });
    await user.clear(server);
    await user.type(server, serverUrl);
  }
  await user.type(await screen.findByLabelText(/标签/), "desk");
  await user.type(screen.getByLabelText("Token", { selector: "input" }), "secret-token");
  await user.type(screen.getByLabelText("应用密钥", { selector: "input" }), "secret-key");
  await user.click(screen.getByRole("button", { name: "登录" }));
}

test("登录后打开工作台且不写入浏览器存储", async () => {
  const { sdk, connect } = sdkFixture();
  render(<App sdk={sdk} />);
  expect(screen.getByRole("textbox", { name: /Mind 服务地址/ })).toHaveValue(location.origin);
  expect(connect).not.toHaveBeenCalled();
  await logIn();
  expect(connect).toHaveBeenCalledWith({ serverUrl: location.origin, label: "desk", token: "secret-token", applicationKey: "secret-key" });
  expect(await screen.findByRole("complementary", { name: "对话导航" })).toBeInTheDocument();
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);
  expect(location.href).not.toContain("secret");
});

test.each([
  ["client_occupied", "该凭据正在另一客户端使用"],
  ["unauthorized", "登录已失效或未获授权"],
  ["upstream_unavailable", "cors_allowed_origins"],
] as const)("%s 显示中文错误并清空秘密输入", async (code, label) => {
  const { sdk, connect } = sdkFixture();
  connect.mockRejectedValueOnce(new TransportError(code));
  render(<App sdk={sdk} />);
  const remote = "https://mind.example:15707";
  await logIn(remote);
  expect(connect.mock.lastCall?.[0].serverUrl).toBe(remote);
  expect(await screen.findByRole("alert")).toHaveTextContent(label);
  expect(screen.getByLabelText("Token", { selector: "input" })).toHaveValue("");
  expect(screen.getByLabelText("应用密钥", { selector: "input" })).toHaveValue("");
  expect(window.localStorage).toHaveLength(0);
  expect(window.sessionStorage).toHaveLength(0);
});
