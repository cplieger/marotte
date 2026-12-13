// ask-checks.ts — State marotte added to the ask.ts copy, kept here so ask.ts's constants stay its source's.

/** The `asksClosed` checks waiting, run again when a question goes live. */
export const asked = new Set<() => void>();
