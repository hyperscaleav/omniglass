// The words every event rule surface uses for the fields both tiers share
// (#3329, one model): the create and edit forms of a component rule and a
// system rule, the draft row a standard authors, and the overrides editor all
// name a field the same way. Only the field a tier reads differs (a sample
// key, or a standard's slots).
export const RULE_FIELD_LABELS = {
  fireCriteria: "Fires when",
  fireSustain: "For at least",
  clearCriteria: "Clears when",
  clearSustain: "Clears after at least",
  severity: "Severity",
} as const;

// A rule with no severity writes its events and opens no alarm: the choice
// that says so, wherever a severity is chosen, and the chip that shows it
// (RuleSeverity) reads "informational".
export const NO_SEVERITY_WORDS = "Informational (no alarm)";
