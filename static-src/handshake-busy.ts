// The handshake's busy chats the store did not hold yet. A cold page's `connected` can land before the first chat
// list, so a chat that list or a header frame adds adopts the in-flight turn the handshake named.

let pending = new Set<string>();

/** Hold `ids`, the stated busy chats the store does not hold; a newer stated handshake replaces them. */
export function holdHandshakeBusy(ids: Iterable<string>): void {
  pending = new Set(ids);
}

/** Whether the latest handshake named `id` busy before the store held it. Consumed, so it seeds one row. */
export function takeHandshakeBusy(id: string): boolean {
  return pending.delete(id);
}

/** `id`'s turn closed, so what the handshake said about it is over. */
export function forgetHandshakeBusy(id: string): void {
  pending.delete(id);
}
