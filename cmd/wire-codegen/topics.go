package main

import (
	"bytes"
	"fmt"
	"strconv"

	"github.com/cplieger/marotte/internal/subject"
)

const topicsFile = "topics.gen.ts"

// topicsTS writes internal/subject's topic table as SUBJECT_KINDS and topicOf, so the page
// scopes the topic emit publishes on. Each row is [shape, prefix]; the shape spellings are the
// switch in topicOf's body below.
func topicsTS() []byte {
	var b bytes.Buffer
	b.WriteString(headerComment)
	b.WriteString("import type { SubjectKind } from \"./types.gen.js\";\n\n")
	b.WriteString("export const SUBJECT_KINDS: readonly SubjectKind[] = [")
	rows := subject.Topics()
	for i, r := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Quote(string(r.Kind)))
	}
	b.WriteString("];\n\n")
	b.WriteString("const TOPICS: Readonly<Record<SubjectKind, readonly [\"broadcast\" | \"run\", string]>> = {\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "  %s: [%s, %s],\n", r.Kind, strconv.Quote(shapeTS(r.Shape)), strconv.Quote(r.Prefix))
	}
	b.WriteString("};\n\n")
	b.WriteString(`/** The hub topic a change of (kind, ref) travels on, "" for a broadcast kind. */
export function topicOf(kind: SubjectKind, ref: string): string {
  const [shape, prefix] = TOPICS[kind];
  switch (shape) {
    case "broadcast":
      return "";
    case "run": {
      const slash = ref.indexOf("/");
      return prefix + (slash < 0 ? ref : ref.slice(0, slash));
    }
  }
}
`)
	return b.Bytes()
}

func shapeTS(s subject.TopicShape) string {
	if s == subject.RunOfRef {
		return "run"
	}
	return "broadcast"
}
