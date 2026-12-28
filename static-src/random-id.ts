/** 128 random bits as hex. Not `crypto.randomUUID`: that exists only in a secure context, and a plain-HTTP LAN origin is
 *  not one. */
export function randomID(): string {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) =>
    b.toString(16).padStart(2, "0"),
  ).join("");
}
