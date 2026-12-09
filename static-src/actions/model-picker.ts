// The account's hidden and ordered model lists (the model card's Manage models panel).

import { apiAction } from "./index.js";
import { stillOr } from "./still-applying.js";
import { decodeModelPicker } from "../wire/decoders.gen.js";
import type { ModelPicker } from "../wire/types.gen.js";

/** One list, whole: KAS replaces the list it names. */
type PickerArgs = { hidden: readonly string[] } | { order: readonly string[] };

// No auto-retry: a timed-out write may have landed. One scope, so the last change is the one the account keeps.
export const setModelPicker = apiAction<PickerArgs, ModelPicker>({
  name: "model.picker",
  effect: "write",
  scope: () => "model.picker",
  request: (body) => ({ method: "PUT", path: "/api/model-picker", body }),
  decode: (data) => decodeModelPicker(data),
  error: stillOr("changing the model list", "Couldn't change the model list", "chat"),
});
