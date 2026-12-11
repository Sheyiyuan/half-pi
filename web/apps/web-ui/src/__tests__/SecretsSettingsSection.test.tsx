import { act, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
  FaceCommandError,
  FaceFeature,
  type FaceSecretMeta,
  type FaceSecretVerifyResult,
  type HandSummary,
} from "@half-pi/face-web-sdk";
import { expect, test, vi } from "vitest";
import { ThemeProvider } from "../components/Theme";
import { SettingsView } from "../features/settings/SettingsView";
import { SDKProvider } from "../sdk/SDKProvider";
import { UIPrefsProvider } from "../sdk/uiPrefs";
import { access, deferred, phaseOnline, sdkFixture } from "./fixture";

const vaultFeatures = [FaceFeature.Secrets, FaceFeature.HandsManage];
const vaultScopes = [
  "face:chat",
  "face:sessions:read",
  "face:sessions:write",
  "face:hands:read",
  "face:secrets:manage",
] as const;

const gpuHand: HandSummary = {
  hand_id: "gpu-box",
  hostname: "gpu01",
  os: "linux",
  arch: "amd64",
  connected: true,
};

const edgeHand: HandSummary = {
  hand_id: "edge-node",
  hostname: "edge01",
  os: "linux",
  arch: "arm64",
  connected: true,
};

function renderSecretsSettings(initial: Parameters<typeof sdkFixture>[0] = {}) {
  const fixture = sdkFixture({
    ...phaseOnline,
    capabilities: access([...vaultScopes], vaultFeatures),
    hands: { "gpu-box": gpuHand, "edge-node": edgeHand },
    ...initial,
  });
  const onClose = vi.fn();
  render(
    <ThemeProvider>
      <UIPrefsProvider>
        <SDKProvider sdk={fixture.sdk}>
          <SettingsView onClose={onClose} initialSection="secrets" />
        </SDKProvider>
      </UIPrefsProvider>
    </ThemeProvider>,
  );
  const user = userEvent.setup();
  return { ...fixture, onClose, user };
}

test("shows security boundary notice and clean fallbacks when Mind lacks secrets.v1 or Face lacks face:secrets:manage", () => {
  const missingFeature = renderSecretsSettings({
    capabilities: access([...vaultScopes], []),
  });
  expect(screen.getByRole("note", { name: "密钥保险箱安全边界" })).toHaveTextContent(
    "密钥明文加密存储在 Mind 保险箱，对 AI 上下文与日志不可见，保存后永不回显；高危凭据建议保持「每次调用需人工确认」。",
  );
  expect(screen.getByText(/当前 Mind 未启用密钥保险箱/)).toHaveTextContent("secrets.v1");
  expect(screen.queryByRole("button", { name: "新增密钥" })).toBeNull();
  expect(missingFeature.sdk.secrets.list).not.toHaveBeenCalled();

  act(() => missingFeature.patch({
    capabilities: access(["face:sessions:read"], [FaceFeature.Secrets]),
  }));
  expect(screen.getByText(/当前身份没有管理密钥保险箱的权限/)).toHaveTextContent("face:secrets:manage");
  expect(screen.queryByRole("button", { name: "新增密钥" })).toBeNull();
  expect(missingFeature.sdk.secrets.list).not.toHaveBeenCalled();
});

test("renders secret cards with vault:<name>, kind, require_confirm, description, allowed_hands, version and updated_at", async () => {
  const sampleSecrets: FaceSecretMeta[] = [
    {
      id: "sec_1",
      name: "github_token",
      description: "GitHub CLI 与发布访问令牌",
      kind: "env",
      version: 1,
      allowed_hands: [],
      require_confirm: true,
      created_at: "2026-12-08T09:00:00Z",
      updated_at: "2026-12-08T10:19:00Z",
    },
    {
      id: "sec_2",
      name: "deploy-ssh-key",
      description: "预发集群 SSH 私钥",
      kind: "file",
      version: 3,
      allowed_hands: ["gpu-box", "prod-runner"],
      require_confirm: false,
      created_at: "2026-12-07T08:00:00Z",
      updated_at: "2026-12-08T11:30:00Z",
    },
  ];

  const { sdk, user } = renderSecretsSettings();
  sdk.secrets.list = vi.fn(async () => ({ secrets: sampleSecrets }));

  await user.click(screen.getByRole("button", { name: "刷新密钥列表" }));
  const list = await screen.findByRole("list", { name: "密钥列表" });
  expect(within(list).getAllByRole("listitem")).toHaveLength(2);
  expect(screen.getByText("共 2 项")).toBeVisible();

  const ghCard = within(within(list).getByRole("heading", { name: "github_token" }).closest("li")!);
  expect(ghCard.getByText("vault:github_token")).toBeVisible();
  expect(ghCard.getByText("环境变量")).toBeVisible();
  expect(ghCard.getByText("每次需人工确认")).toBeVisible();
  expect(ghCard.getByText("v1")).toBeVisible();
  expect(ghCard.getByText("GitHub CLI 与发布访问令牌")).toBeVisible();
  expect(ghCard.getByText("任意已授权 Hand")).toBeVisible();
  expect(ghCard.getByText(/2026-12-08 10:19 UTC/)).toBeVisible();

  const sshCard = within(within(list).getByRole("heading", { name: "deploy-ssh-key" }).closest("li")!);
  expect(sshCard.getByText("vault:deploy-ssh-key")).toBeVisible();
  expect(sshCard.getByText("临时文件")).toBeVisible();
  expect(sshCard.getByText("允许自动审批")).toBeVisible();
  expect(sshCard.getByText("v3")).toBeVisible();
  expect(sshCard.getByText("预发集群 SSH 私钥")).toBeVisible();
  expect(sshCard.getByText("gpu-box")).toBeVisible();
  expect(sshCard.getByText("prod-runner")).toBeVisible();
  expect(sshCard.getByText(/2026-12-08 11:30 UTC/)).toBeVisible();
});

test("creates and rotates secrets with Write-Only password input, eye toggle, Hand selection, and zero browser storage leakage", async () => {
  window.localStorage.clear();
  window.sessionStorage.clear();
  const initialPlaintext = "ghp_SuperSecretInitialToken999";
  const rotatedPlaintext = "ghp_RotatedSecretValue888777";

  const { sdk, user } = renderSecretsSettings();

  // Open create form
  await user.click(await screen.findByRole("button", { name: "新增密钥" }));
  const createForm = within(screen.getByRole("form", { name: "新增密钥" }));

  const nameInput = createForm.getByRole("textbox", { name: "密钥名称" });
  const descInput = createForm.getByRole("textbox", { name: "用途说明" });
  const valueInput = createForm.getByLabelText("密钥明文") as HTMLInputElement;
  const confirmSwitch = createForm.getByRole("switch", { name: "每次调用需人工确认" });

  // Defaults: env kind selected, require_confirm checked, password masked
  expect(createForm.getByRole("button", { name: "环境变量", pressed: true })).toBeVisible();
  expect(confirmSwitch).toHaveAttribute("aria-checked", "true");
  expect(valueInput.type).toBe("password");
  expect(createForm.getByText(/请勿在用途说明中填写任何密钥明文/)).toBeVisible();

  // Client-side validation rejects invalid secret name
  await user.type(nameInput, "INVALID_UPPER");
  await user.type(valueInput, initialPlaintext);
  await user.click(createForm.getByRole("button", { name: "保存密钥" }));
  expect(createForm.getByRole("alert")).toHaveTextContent(/\^\[a-z\]\[a-z0-9_-\]\{1,63\}\$/);
  expect(sdk.secrets.upsert).not.toHaveBeenCalled();

  // Client-side validation rejects secret values < 6 bytes and wipes input
  await user.clear(nameInput);
  await user.type(nameInput, "github_token");
  await user.clear(valueInput);
  await user.type(valueInput, "12345");
  expect(createForm.getByText(/当前 5 字节/)).toBeVisible();
  await user.click(createForm.getByRole("button", { name: "保存密钥" }));
  expect(createForm.getByRole("alert")).toHaveTextContent(/至少需要 6 字节/);
  expect(valueInput).toHaveValue("");
  expect(sdk.secrets.upsert).not.toHaveBeenCalled();

  // Eye toggle reveals while typing and hides again
  await user.type(valueInput, initialPlaintext);
  expect(valueInput.type).toBe("password");
  await user.click(createForm.getByRole("button", { name: "显示密钥明文" }));
  expect(valueInput.type).toBe("text");
  await user.click(createForm.getByRole("button", { name: "隐藏密钥明文" }));
  expect(valueInput.type).toBe("password");

  // Select Hand pill + custom Hand ID, switch kind to file, toggle require_confirm off
  await user.type(descInput, "仓库自动化令牌");
  await user.click(createForm.getByRole("button", { name: "临时文件" }));
  const handGroup = within(createForm.getByRole("group", { name: "可选 Hand 设备" }));
  await user.click(handGroup.getByRole("button", { name: "gpu-box" }));
  await user.type(createForm.getByRole("textbox", { name: "自定义允许的 Hand ID" }), "ci-worker-01");
  await user.click(createForm.getByRole("button", { name: "添加设备限制" }));
  await user.click(confirmSwitch);
  expect(confirmSwitch).toHaveAttribute("aria-checked", "false");

  // Gate upsert promise so we can verify valueInput is cleared IMMEDIATELY on submit before response arrives
  const pendingUpsert = deferred<{ secret: FaceSecretMeta }>();
  const baseUpsert = sdk.secrets.upsert;
  sdk.secrets.upsert = vi.fn(input => {
    void baseUpsert(input);
    return pendingUpsert.promise;
  });

  await user.click(createForm.getByRole("button", { name: "保存密钥" }));
  expect(valueInput).toHaveValue("");
  expect(sdk.secrets.upsert).toHaveBeenCalledWith({
    name: "github_token",
    description: "仓库自动化令牌",
    kind: "file",
    value: initialPlaintext,
    allowed_hands: ["gpu-box", "ci-worker-01"],
    require_confirm: false,
  });

  const listAfterCreate = await sdk.secrets.list();
  pendingUpsert.resolve({ secret: listAfterCreate.secrets[0]! });
  sdk.secrets.upsert = baseUpsert;

  const list = await screen.findByRole("list", { name: "密钥列表" });
  const card = within(within(list).getByRole("heading", { name: "github_token" }).closest("li")!);
  expect(card.getByText("vault:github_token")).toBeVisible();
  expect(card.getByText("临时文件")).toBeVisible();
  expect(card.getByText("允许自动审批")).toBeVisible();
  expect(card.getByText("v1")).toBeVisible();
  expect(card.getByText("ci-worker-01")).toBeVisible();

  // Rotate existing secret -> name is readOnly, version increments to v2, allowed_hands can be cleared to all Hands
  await user.click(card.getByRole("button", { name: "轮换更新 github_token" }));
  const rotateForm = within(screen.getByRole("form", { name: "轮换更新 github_token" }));
  const rotateNameInput = rotateForm.getByRole("textbox", { name: "密钥名称" });
  expect(rotateNameInput).toHaveAttribute("readonly");
  expect(rotateNameInput).toHaveValue("github_token");
  expect(rotateForm.getByText("当前 v1 → v2")).toBeVisible();

  await user.click(rotateForm.getByRole("button", { name: "环境变量" }));
  await user.click(rotateForm.getByRole("button", { name: "允许全部设备" }));
  await user.click(rotateForm.getByRole("switch", { name: "每次调用需人工确认" }));
  await user.type(rotateForm.getByLabelText("密钥明文"), rotatedPlaintext);
  await user.click(rotateForm.getByRole("button", { name: "保存新密钥" }));

  expect(sdk.secrets.upsert).toHaveBeenLastCalledWith({
    name: "github_token",
    description: "仓库自动化令牌",
    kind: "env",
    value: rotatedPlaintext,
    allowed_hands: [],
    require_confirm: true,
  });

  const updatedCard = within(within(await screen.findByRole("list", { name: "密钥列表" }))
    .getByRole("heading", { name: "github_token" }).closest("li")!);
  expect(updatedCard.getByText("v2")).toBeVisible();
  expect(updatedCard.getByText("环境变量")).toBeVisible();
  expect(updatedCard.getByText("每次需人工确认")).toBeVisible();
  expect(updatedCard.getByText("任意已授权 Hand")).toBeVisible();

  // Security invariant: secret values NEVER appear in DOM, SDK state, localStorage, or sessionStorage
  expect(document.body.textContent).not.toContain(initialPlaintext);
  expect(document.body.textContent).not.toContain(rotatedPlaintext);
  expect(JSON.stringify(sdk.getState())).not.toContain(initialPlaintext);
  expect(JSON.stringify(sdk.getState())).not.toContain(rotatedPlaintext);
  expect(JSON.stringify(window.localStorage)).not.toContain(initialPlaintext);
  expect(JSON.stringify(window.localStorage)).not.toContain(rotatedPlaintext);
  expect(JSON.stringify(window.sessionStorage)).not.toContain(initialPlaintext);
  expect(JSON.stringify(window.sessionStorage)).not.toContain(rotatedPlaintext);
});

test("verifies secret candidate inline (matched, unmatched, rate_limited), clears candidate input immediately, and deletes with confirmation", async () => {
  const realSecret = "sec_ProdDatabasePassword2026";
  const wrongSecret = "sec_OldWrongPassword0000";
  const { sdk, user } = renderSecretsSettings();

  await sdk.secrets.upsert({
    name: "db_password",
    description: "主库只读密码",
    kind: "env",
    value: realSecret,
  });
  await user.click(await screen.findByRole("button", { name: "刷新密钥列表" }));

  const list = await screen.findByRole("list", { name: "密钥列表" });
  const card = within(within(list).getByRole("heading", { name: "db_password" }).closest("li")!);

  // Open inline verify panel
  await user.click(card.getByRole("button", { name: "核验 db_password" }));
  const verifyForm = within(card.getByRole("form", { name: "核验密钥 db_password" }));
  const candidateInput = verifyForm.getByLabelText("候选密钥值 db_password") as HTMLInputElement;
  expect(candidateInput.type).toBe("password");

  // Gate verify promise to prove candidateInput is cleared immediately on submit
  const pendingVerify = deferred<FaceSecretVerifyResult>();
  const baseVerify = sdk.secrets.verify;
  sdk.secrets.verify = vi.fn(() => pendingVerify.promise);

  await user.type(candidateInput, realSecret);
  await user.click(verifyForm.getByRole("button", { name: "开始核验" }));
  expect(candidateInput).toHaveValue("");
  expect(sdk.secrets.verify).toHaveBeenCalledWith({ name: "db_password", candidate: realSecret });

  pendingVerify.resolve({ name: "db_password", matched: true });
  sdk.secrets.verify = baseVerify;
  expect(await verifyForm.findByText("一致")).toBeVisible();

  // Verify wrong candidate -> shows 不一致 and clears input immediately
  await user.type(candidateInput, wrongSecret);
  await user.click(verifyForm.getByRole("button", { name: "开始核验" }));
  expect(candidateInput).toHaveValue("");
  expect(await verifyForm.findByText("不一致")).toBeVisible();

  // Rate-limited error -> shows localized rate-limit alert and still clears candidate input immediately
  sdk.secrets.verify = vi.fn(async () => {
    throw new FaceCommandError("rate_limited", true);
  });
  await user.type(candidateInput, wrongSecret);
  await user.click(verifyForm.getByRole("button", { name: "开始核验" }));
  expect(candidateInput).toHaveValue("");
  expect(await verifyForm.findByRole("alert")).toHaveTextContent("核验过于频繁，请稍后再试。");

  // Candidate values NEVER touch Web Storage or SDK state
  expect(JSON.stringify(sdk.getState())).not.toContain(realSecret);
  expect(JSON.stringify(sdk.getState())).not.toContain(wrongSecret);
  expect(JSON.stringify(window.localStorage)).not.toContain(realSecret);
  expect(JSON.stringify(window.sessionStorage)).not.toContain(realSecret);

  // Inline delete confirmation: cancel first, then confirm delete
  await user.click(card.getByRole("button", { name: "删除 db_password" }));
  const confirmRegion = within(card.getByRole("region", { name: "确认删除 db_password" }));
  await user.click(confirmRegion.getByRole("button", { name: "取消" }));
  expect(card.queryByRole("region", { name: "确认删除 db_password" })).toBeNull();
  expect(sdk.secrets.delete).not.toHaveBeenCalled();

  await user.click(card.getByRole("button", { name: "删除 db_password" }));
  await user.click(within(card.getByRole("region", { name: "确认删除 db_password" }))
    .getByRole("button", { name: "确认删除" }));
  expect(sdk.secrets.delete).toHaveBeenCalledWith("db_password");
  expect(screen.queryByRole("heading", { name: "db_password" })).toBeNull();
  expect(await screen.findByText(/保险箱中暂无已存储的密钥/)).toBeVisible();
});
