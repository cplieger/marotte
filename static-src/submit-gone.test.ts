// The terminal 409 classes: "chat_not_found" (a tombstoned chat answers "gone") and "chat_closed" (a
// close of the chat committed after the send began answers "closed"). Each is a refusal with the text
// handed back; never "sent", never a steer or a queued row. Real store; send primitive, steer and
// queue actions mocked.

import { describe, it, expect, vi, beforeEach } from "vitest";

const {
  mockSendPromptTo,
  mockTakeAttachments,
  mockAddAttachmentTo,
  mockAttachmentGeneration,
  mockTypedCommand,
  mockInvokesCatalog,
  mockLeadsWithCatalog,
  mockClearAgentDown,
  mockReportSendRefused,
  mockRestoreFailedSend,
  mockChatNotice,
} = vi.hoisted(() => ({
  mockSendPromptTo: vi.fn(),
  mockTakeAttachments: vi.fn(() => [] as unknown[]),
  mockAddAttachmentTo: vi.fn(),
  mockAttachmentGeneration: vi.fn(() => 0),
  mockTypedCommand: vi.fn(() => false),
  mockInvokesCatalog: vi.fn(() => false),
  mockLeadsWithCatalog: vi.fn(() => false),
  mockClearAgentDown: vi.fn(),
  mockReportSendRefused: vi.fn(),
  mockRestoreFailedSend: vi.fn(),
  mockChatNotice: vi.fn(),
}));

vi.mock("./chat-commands.js", () => ({ sendPromptTo: mockSendPromptTo }));
vi.mock("./notice-subject.js", () => ({ chatNotice: mockChatNotice }));
vi.mock("./typed-commands.js", () => ({
  handleTypedCommand: mockTypedCommand,
  terminalCommandRefusal: () => null,
}));
vi.mock("./slash-menu.js", () => ({
  invokesCatalogCommand: mockInvokesCatalog,
  leadsWithCatalogCommand: mockLeadsWithCatalog,
}));
vi.mock("./attachments.js", () => ({
  takeAttachments: mockTakeAttachments,
  hasAttachments: vi.fn(() => false),
  addAttachmentTo: mockAddAttachmentTo,
  attachmentGeneration: mockAttachmentGeneration,
}));
vi.mock("./send-state.js", () => ({
  setAgentDown: undefined,
  setSSEStatus: undefined,
  clearAgentDown: mockClearAgentDown,
  reportSendRefused: mockReportSendRefused,
}));
vi.mock("./composer-state.js", () => ({
  adoptUnownedComposer: vi.fn(),
  giveBackComposerText: mockRestoreFailedSend,
  retargetComposer: vi.fn(),
  saveComposerState: vi.fn(),
  restoreComposerState: vi.fn(),
  flushComposerDraft: vi.fn(),
  dropComposerState: vi.fn(),
  seedComposerState: vi.fn(),
  adoptRemoteComposerState: vi.fn(),
  noteComposerText: vi.fn(),
  initComposerState: vi.fn(),
  _resetComposerStateForTest: vi.fn(),
}));

import { submitPrompt } from "./submit.js";
import { setSessions, setActive } from "./store.js";
import type { Session } from "./types.js";

function makeSession(id: string): Session {
  return {
    id,
    name: "test",
    model: "model-x",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: {
      context_pct: 0,
      context_size: 0,
      credits: 0,
      last_turn_ms: 0,
    },
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

function resetStore(id: string): void {
  setSessions([makeSession(id)]);
  setActive(id);
}

beforeEach(() => {
  vi.clearAllMocks();
  mockTakeAttachments.mockReturnValue([]);
  mockAttachmentGeneration.mockReturnValue(0);
  mockTypedCommand.mockReturnValue(false);
  mockSendPromptTo.mockResolvedValue("gone");
});

describe("submitPrompt on a 409 chat_not_found refusal", () => {
  it("reports failure rather than falling through to sent", async () => {
    resetStore("c1");
    expect(await submitPrompt("c1", "hello")).toBe("failed");
  });

  it("never attempts a steer, because there is no turn to join", async () => {
    resetStore("c1");
    await submitPrompt("c1", "hello");
    expect(mockSendPromptTo).toHaveBeenCalledTimes(1);
  });

  it("renders the chat-gone face through send-state's error surface", async () => {
    resetStore("c1");
    await submitPrompt("c1", "hello");
    expect(mockReportSendRefused).toHaveBeenCalledTimes(1);
    expect(String(mockReportSendRefused.mock.calls[0]?.[0])).toMatch(/no longer exists/);
    expect(mockReportSendRefused.mock.calls[0]?.[1]).toEqual({ retry: false });
  });

  it("hands the text and the attachments back, because nothing was persisted", async () => {
    resetStore("c1");
    mockTakeAttachments.mockReturnValue([{ path: "a.ts" }]);
    await submitPrompt("c1", "hello");
    expect(mockRestoreFailedSend).toHaveBeenCalledWith("c1", "hello");
    expect(mockAddAttachmentTo).toHaveBeenCalledWith("c1", "a.ts", 0);
  });
});

describe("submitPrompt on a 409 chat_closed refusal", () => {
  beforeEach(() => {
    mockSendPromptTo.mockResolvedValue("closed");
  });

  it("reports failure rather than falling through to sent", async () => {
    resetStore("c1");
    expect(await submitPrompt("c1", "hello")).toBe("failed");
  });

  it("never steers or queues the text, because the closed chat's turn is gone", async () => {
    resetStore("c1");
    await submitPrompt("c1", "hello");
    expect(mockSendPromptTo).toHaveBeenCalledTimes(1);
  });

  it("renders the chat-closed face through send-state's error surface", async () => {
    resetStore("c1");
    await submitPrompt("c1", "hello");
    expect(mockReportSendRefused).toHaveBeenCalledTimes(1);
    expect(mockReportSendRefused).toHaveBeenCalledWith(
      "This chat was closed, so the message was not sent.",
      { retry: false },
    );
  });

  it("hands the text back as that chat's draft", async () => {
    resetStore("c1");
    await submitPrompt("c1", "hello");
    expect(mockRestoreFailedSend).toHaveBeenCalledWith("c1", "hello");
  });
});

describe("submitPrompt on a Bot's refusal", () => {
  for (const refused of ["bot_draft", "bot_closed"] as const) {
    it(`says ${refused} in the server's words and hands the text back`, async () => {
      mockSendPromptTo.mockResolvedValue({ refused, words: "This Bot cannot take it" });
      resetStore("c1");
      expect(await submitPrompt("c1", "hello")).toBe("failed");
      expect(mockReportSendRefused).toHaveBeenCalledWith("This Bot cannot take it", {
        retry: false,
      });
      expect(mockRestoreFailedSend).toHaveBeenCalledWith("c1", "hello");
    });
  }
});

describe("submitPrompt on a 409 resent refusal", () => {
  beforeEach(() => {
    mockSendPromptTo.mockResolvedValue("resent");
  });

  it("keeps the words out of the box, since the sign-in's resend already sent them, and says so", async () => {
    resetStore("c1");
    expect(await submitPrompt("c1", "hello")).toBe("sent");
    expect(mockRestoreFailedSend).not.toHaveBeenCalled();
    expect(mockReportSendRefused).not.toHaveBeenCalled();
    expect(mockChatNotice).toHaveBeenCalledWith(
      "c1",
      "This message was already sent again once the sign-in came back.",
    );
  });
});
