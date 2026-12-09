// The workspace's mode, model, effort and output style catalog: ONE reader of `GET /api/config-template`, because
// the endpoint is an agent engine call and a second reader seeding the same surfaces costs another
// engine round trip per boot and per gap.

import type { ModelInfo, SessionModel } from "./types.js";
import { apiGetTyped } from "./api-client.js";
import { BUS_CATALOG_MODELS, emitBus } from "./bus.js";
import { observeStamp } from "./subject-versions.js";
import { decodeConfigTemplateResponse } from "./wire/decoders.gen.js";
import type { ConfigTemplateResponse } from "./wire/types.gen.js";
import { CATALOG_REQUEST_TIMEOUT_MS, catalogRefused, refreshCatalog } from "./model-catalog.js";
import { setCatalogModes } from "./roles.js";
import { setCatalogModels, setCatalogPhase } from "./model-list.js";
import { refreshContextUI } from "./context-ui.js";
import { setCatalogOutputStyles } from "./output-style.js";
import { MODEL_CONTEXT_SIZES, contextSizeFor, getActive, parseContextSize } from "./store.js";

/** One catalog entry, mapped from the wire `SessionModel` to the client's `ModelInfo`. */
function toModelInfo(m: SessionModel): ModelInfo {
  return {
    model_id: m.id,
    model_name: m.name,
    ...(m.description === undefined || m.description === "" ? {} : { description: m.description }),
    ...(m.rate_multiplier === undefined ? {} : { rate_multiplier: m.rate_multiplier }),
    ...(m.thinking_toggleable === true ? { thinking_toggleable: true } : {}),
    ...(m.thinking_default_off === true ? { thinking_default_off: true } : {}),
    ...(m.is_default === true ? { is_default: true } : {}),
    ...(m.default_effort_level === undefined || m.default_effort_level === ""
      ? {}
      : { default_effort_level: m.default_effort_level }),
    ...(m.effort_tiers === undefined || m.effort_tiers.length === 0
      ? {}
      : { effort_tiers: m.effort_tiers }),
  };
}

/** Fetch the workspace catalog and seed every control that reads it. */
export function fetchCatalog(
  opts: { readonly reset?: boolean; readonly signal?: AbortSignal } = {},
): Promise<void> {
  return refreshCatalog<ConfigTemplateResponse>(
    {
      // Through the GENERATED decoder: an inline `apiGet<{modes: …}>` is a CLAIM rather than a
      // check, so a server answering `{}` or `modes: null` produced a TypeError inside the boot
      // path.
      read: (signal) =>
        apiGetTyped(
          "/api/config-template",
          decodeConfigTemplateResponse,
          signal,
          CATALOG_REQUEST_TIMEOUT_MS,
        ),
      apply: (d) => {
        // The `catalog` digest stamp, once the answer is applied below. First rather than last only
        // because nothing below can fail: every arm is a store write.
        observeStamp(d.subject);
        // ONE rule over both: an EMPTY list is the absence of a vocabulary rather than a value,
        // so it never replaces one an earlier answer landed. Per list because each arrives empty
        // on its own, a merely COLD cache included. `models_all_hidden` marks the one empty model
        // list that is an answer: the account was advertised models and the picker hides every one.
        if (d.modes.length > 0) {
          setCatalogModes(d.modes);
        }
        if (d.models.length > 0 || d.models_all_hidden === true) {
          populateModels(d.models.map(toModelInfo), catalogStamp(d.subject));
        }
        if (d.output_styles.length > 0) {
          setCatalogOutputStyles(d.output_styles);
        }
        const active = getActive();
        if (active !== undefined) {
          // The context-size table is filled from the model DESCRIPTIONS just landed, so this is
          // the first moment a chat whose window nothing stated can learn it.
          if (active.usage.context_size === 0 && active.model !== "") {
            active.usage.context_size = contextSizeFor(active.model);
          }
          // The model pill names the chat's reasoning tier from the model's catalog tiers and
          // default. Nothing else repaints it on this path.
          refreshContextUI(active);
        }
      },
      setPhase: setCatalogPhase,
    },
    opts,
  );
}

/** Ask for the catalog again, now, when its newest read answered nothing usable. */
export function rereadRefusedCatalog(): void {
  if (catalogRefused()) {
    void fetchCatalog({ reset: true });
  }
}

/** The catalog stamp a verdict is asked at: the version qualified by the process epoch, because a restarted server
 *  counts again from its own start and an equal counter from another process is another catalog. "" when none. */
function catalogStamp(subject: ConfigTemplateResponse["subject"]): string {
  const version = subject?.version ?? "";
  if (version === "") {
    return "";
  }
  return `${subject?.epoch ?? ""}/${version}`;
}

function populateModels(models: ModelInfo[], version: string): void {
  for (const m of models) {
    if (m.description !== undefined && !MODEL_CONTEXT_SIZES.has(m.model_id)) {
      const size = parseContextSize(m.description);
      if (size !== undefined) {
        MODEL_CONTEXT_SIZES.set(m.model_id, size);
      }
    }
  }
  setCatalogModels(models, version);
  emitBus(BUS_CATALOG_MODELS);
}
