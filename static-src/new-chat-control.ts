import { createChat } from "./actions/chat.js";
import { createBot } from "./actions/bots.js";
import { guardDuplicateActivation } from "./platform.js";
import { bindLoadingSpinner } from "./spinner.js";

/** Wire the New chat button: `create` runs once per activation, and the button shows its busy face
 *  from any create's dispatch to its answer, whichever door dispatched it. */
export function initNewChatControl(btn: HTMLButtonElement, create: () => void): void {
  btn.addEventListener("click", guardDuplicateActivation(create));
  bindLoadingSpinner(createChat.name, btn);
}

/** Wire the New Bot button as New chat is wired; each activation also dismisses the phone drawer,
 *  without waiting for the draft. */
export function initNewBotControl(
  btn: HTMLButtonElement,
  drawer: HTMLElement,
  create: () => unknown,
): void {
  btn.addEventListener(
    "click",
    guardDuplicateActivation(() => {
      void create();
      drawer.classList.remove("open");
    }),
  );
  bindLoadingSpinner(createBot.name, btn);
}
