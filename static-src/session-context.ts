// Session context: kiro-cli's saved effort level per model (chat.modelDefaults), which a new chat on that model
// opens with. Separated from app.ts so multiple modules can read without going through the orchestrator.

class SessionContextController {
  /** A model with no entry has nothing for a new chat to open with and falls through to that model's
   *  own default tier. */
  private effortDefaults: Record<string, string> = {};

  getEffortDefaultFor(model: string): string {
    // A model id is arbitrary text, so an inherited member (`constructor`) must answer like an
    // absent one rather than like an entry.
    if (model === "" || !Object.hasOwn(this.effortDefaults, model)) {
      return "";
    }
    return this.effortDefaults[model] ?? "";
  }
  restoreEffortDefaults(byModel: Record<string, string> | undefined): void {
    if (byModel !== undefined) {
      this.effortDefaults = { ...byModel };
    }
  }
}

const instance = new SessionContextController();

/** The level kiro-cli saved for `model`; "" when that model has none. The per-model lookup is what
 *  stops a tier chosen on one model overriding another model's default: the server's seed read
 *  applies the same scope, or the pill lies about what the session runs. */
export function getEffortDefaultFor(model: string): string {
  return instance.getEffortDefaultFor(model);
}

/** Adopt effort_defaults from settings on startup and from the settings_updated SSE.
 *  Cache-only: the server saves the default, inside the set_effort command that justifies it,
 *  so this side never patches. */
export function restoreEffortDefaults(byModel: Record<string, string> | undefined): void {
  instance.restoreEffortDefaults(byModel);
}
