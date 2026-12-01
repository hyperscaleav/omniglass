## default-flip-reroutes-script-profile (fixed)

- **Cue:** a default changes (a scenario, a mode, a size) and a script that passes no flag for
  it now runs down a different code path, which fills an option the script left unset with its
  own fallback in place of the one the old path picked.
- **Failure:** the script's runs change behavior with no line of the script changed (#2933: the
  recorders' throwaway lab moved from the dev path, where an unset cadence picked the walkthrough
  profile for a throwaway lab, to the scale path, which forced the lab profile, so every
  recording would have run at a 10s probe and a 60s report window its waits were not timed to).
- **Fix:** for each option the moved callers leave unset, read the new path's fallback beside the
  old one, and pin the script's case in a test (`TestLabRunDefaultsToTheCorporateWorldWithTheTrainingScene`
  asserts the script lab's cadence).
