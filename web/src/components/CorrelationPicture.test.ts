import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { TERMS } from "./CorrelationPicture";

// Every term on the form is in the glossary, and its tooltip says what the
// glossary says (#3759).
const glossary = readFileSync(join(__dirname, "../../../internal/vocab/terms.yaml"), "utf8");

describe("the form's term tooltips", () => {
  it.each(Object.entries(TERMS))("says %s as the glossary defines it", (word, tip) => {
    const row = new RegExp(`^  - word: ${word}\\n(?:    .*\\n)*?    definition: (.*)$`, "m").exec(glossary);
    expect(row?.[1]?.replace(/^'|'$/g, "").replace(/''/g, "'")).toBe(tip);
  });
});
