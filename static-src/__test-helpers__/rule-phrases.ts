// The catalogue and the server's own phrases, written by internal/rule's TestClientPhraseFixture.
import raw from "../__fixtures__/rule-phrases.json?raw";
import type { RuleCatalog, RuleLeaf, RuleTrigger } from "../wire/types.gen.js";

interface PhraseCase<T> {
  readonly name: string;
  readonly phrase: string;
  readonly trigger?: T;
  readonly leaf?: T;
}

interface Fixture {
  readonly catalog: RuleCatalog;
  readonly triggers: readonly PhraseCase<RuleTrigger>[];
  readonly leaves: readonly PhraseCase<RuleLeaf>[];
}

const fixture = JSON.parse(raw) as Fixture;

export const CATALOG: RuleCatalog = fixture.catalog;

export const TRIGGER_PHRASES = fixture.triggers.map((c) => ({
  name: c.name,
  phrase: c.phrase,
  trigger: c.trigger as RuleTrigger,
}));

export const LEAF_PHRASES = fixture.leaves.map((c) => ({
  name: c.name,
  phrase: c.phrase,
  leaf: c.leaf as RuleLeaf,
}));
