// Wires @cplieger/reactive/actions to marotte's toast, api-client and transport layers. Import once at
// startup (app.ts) before any action dispatch.

import { configure, configureApi, configureTransport } from "@cplieger/reactive/actions";
import { actionNotice, subjectName } from "../notice-subject.js";
import { configureSubjectNotice, takeSubject } from "./subject.js";
import { epochFetch } from "../server-epoch.js";
import { send as transportSend } from "../transport.js";
import { noticeWords } from "./server-sentence.js";
import { forAction } from "./transport-result.js";

export function initActions(): void {
  configure({
    success: (msg) => {
      const { subject, name } = takeSubject();
      actionNotice(subject, msg, "success", undefined, name);
    },
    error: (n) => {
      const { subject, name } = takeSubject();
      actionNotice(subject, noticeWords(n), "error", n.retry, name);
    },
  });
  configureSubjectNotice(actionNotice, subjectName);
  configureApi({ fetchFn: epochFetch, credentials: "same-origin" });

  configureTransport(async (cmd, { signal }) =>
    forAction(
      await transportSend(cmd as Parameters<typeof transportSend>[0], {
        signal,
        reportSendState: false,
      }),
    ),
  );
}
