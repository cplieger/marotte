// The shared ruleset is ./eslint.config.base.mjs, synced from cplieger/ci;
// this file adds marotte's deltas.
import tseslint from "typescript-eslint";

import baseConfig from "./eslint.config.base.mjs";

// The client traces its connection and SSE frames with console.debug. Set on the
// base's own rules entry so the base's test entry, which turns no-console off,
// still follows it.
const allowDebug = (config) =>
  config.files === undefined && config.rules?.["no-console"]
    ? {
        ...config,
        rules: { ...config.rules, "no-console": ["warn", { allow: ["warn", "error", "debug"] }] },
      }
    : config;

// marotte is outside the fleet's web UI rules until its own refactor, so it drops every
// @cplieger/ui design-language block the synced base adds (cplieger/ci's synced-files.md).
const outsideUIRules = (config) => config.name !== "cplieger/ui-recommended";

export default [
  ...baseConfig.filter(outsideUIRules).map(allowDebug),
  { ignores: ["**/__test-helpers__/**"] },
  {
    // Typed by `npm run typecheck:tests` (tsconfig.test.json), not here.
    files: ["scripts/*.ts", "fc-strict-setup.ts", "perf/views.ts", "perf/route-of.ts"],
    ...tseslint.configs.disableTypeChecked,
  },
  {
    // A build script reports its measurement on stdout.
    files: ["scripts/*.ts"],
    rules: { "no-console": "off" },
  },
  {
    // The performance harness's Node drivers, which tests/perf/run.sh runs. The functions they
    // hand to page.evaluate run in the page.
    files: ["perf/*.mjs"],
    ...tseslint.configs.disableTypeChecked,
    languageOptions: {
      ...tseslint.configs.disableTypeChecked.languageOptions,
      globals: {
        process: "readonly",
        Buffer: "readonly",
        CSS: "readonly",
        PointerEvent: "readonly",
      },
    },
    rules: { ...tseslint.configs.disableTypeChecked.rules, "no-console": "off" },
  },
  {
    // dom.ts owns page-wide lookups. The audit walkers are serialised into the page and may use
    // only page globals (audit/walkers.ts), so they cannot import it. legacy-ui/ is the moved widget
    // library, kept as it shipped: its page-wide reads find dialogs, not marotte's surfaces.
    files: ["**/*.ts"],
    ignores: ["dom.ts", "audit/**", "legacy-ui/**", "**/*.test.ts", "scripts/**"],
    rules: {
      "no-restricted-syntax": [
        "error",
        {
          selector:
            "MemberExpression[object.name='document'][property.name=/^(getElementById|querySelector|querySelectorAll)$/]",
          message: "Look elements up through dom.ts (byId, maybeEl, queryEl, queryAll).",
        },
        {
          selector:
            "MemberExpression[object.object.name='document'][object.property.name=/^(body|documentElement)$/][property.name=/^(querySelector|querySelectorAll|getElementsByClassName|getElementsByTagName)$/]",
          message:
            "Look elements up through dom.ts (queryEl, queryAll), which searches the parked surfaces too.",
        },
        {
          selector:
            "CallExpression > Identifier.arguments[name='document'], LogicalExpression > Identifier[name='document']",
          message:
            "Walk the page through dom.ts pageRoots(), which covers the parked surfaces too.",
        },
      ],
    },
  },
];
