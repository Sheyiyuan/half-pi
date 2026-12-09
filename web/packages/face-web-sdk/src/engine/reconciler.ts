import { FaceFeature as F } from "../protocol/wire.js";
import type { Engine } from "./sdk.js";
import { hasScope } from "../stores/reducer.js";
import { SDKError } from "../transport/transport.js";

export async function reconcile(engine: Engine, generation: number): Promise<void> {
  engine.beginBuffer();
  engine.patch({ mindStatus: "negotiating" });
  const caps = await engine.data("capabilities.get", { accept_features: engine.extensionFeatures() });
  engine.checkGeneration(generation);
  if (!engine.applyCapabilities(caps)) throw new SDKError("disconnected");
  engine.checkGeneration(generation);
  engine.patch({ mindStatus: "reconciling" });
  if (hasScope(engine.state(), "face:sessions:read")) {
    await engine.subscribeToConversations();
    await engine.domains.listConversations();
  }
  if (engine.hasFeature(F.Models) && engine.models.canRead()) await engine.models.loadCatalog();
  if (engine.hasFeature(F.Projects) && hasScope(engine.state(), "face:sessions:read")) await engine.projects.loadProjects();
  if (engine.hasFeature(F.Settings) && engine.settings.canRead()) await engine.settings.loadSettings();
  if (hasScope(engine.state(), "face:hands:read")) await engine.domains.listHands();
  const selection = engine.state().selection;
  if (!selection.isDraftNew && hasScope(engine.state(), "face:sessions:read")) {
    await engine.snapshot(selection.id);
  }
  engine.flushBuffer(generation);
  await engine.chats.recover(generation);
  if (!selection.isDraftNew && engine.hasFeature(F.Reports) && hasScope(engine.state(), "face:sessions:read")) {
    await engine.domains.catchUpReports(selection.id);
  }
  await engine.domains.refreshWatchedWork(generation);
  engine.checkGeneration(generation);
  engine.patch({ mindStatus: "ready", lastSyncedAt: Date.now() });
}
