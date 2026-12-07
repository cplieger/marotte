// Types for the Vite forms the code reads: the `?raw` query suffix, `import.meta.glob` and the mode vitest runs in.

declare module "*?raw" {
  const contents: string;
  export default contents;
}

interface ImportMetaEnv {
  readonly MODE: string;
}

interface ImportMeta {
  readonly env: ImportMetaEnv;
  /** Vite's build-time directory import. Returns one entry per matching file, keyed by the
   *  specifier as written relative to the importing module. */
  glob<T = unknown>(
    pattern: string | string[],
    options?: {
      query?: string;
      import?: string;
      eager?: boolean;
    },
  ): Record<string, T>;
}
