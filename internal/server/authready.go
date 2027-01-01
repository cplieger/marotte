package server

// The readiness reason for a dead sign-in: a failed vend leaves KAS running
// unauthenticated, so readiness reports it. The prefix must NOT begin with "kiro-cli"
// (static-src/runtime-health.ts reads that prefix as an install verdict) and IS the prefix
// it matches for the sign-in family. A fixed literal: /healthz is unauthenticated.
// TestAuthReasonIsTheClientContract pins it; change runtime-health.ts in the same commit.
const reasonSignIn = "sign-in required"

// reasonChats is the readiness reason while the database of the chats is not open. runtime-health.ts compares the whole
// literal, so change it there in the same commit.
const reasonChats = "chats cannot be opened"

// reasonSetup is the same for what was set up. Both go once sqlitestore has a condition for a file that does not open
// (store_unreadable): then it stands among Server.standing.
const reasonSetup = "settings cannot be opened"
