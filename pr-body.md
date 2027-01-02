The catalog now ships a Network Switch component type under Network Device.
People who build systems can ask for a switch alone, while a slot that asks for a network device still takes one.
A type a customer already made with that name is kept.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

**Needs you:** nothing
**Risk:** low, adds one catalog row

Closes #4606

<details><summary>Details for reviewers</summary>

- **Scope:** the type, and the three Gantry PoE lab switches and their simulator moved under it. No shipped product or driver outside the lab is a switch.
- **Not in this PR:** picking the type on a correlation rule, which the issue's user flow shows, needs a picker that is not built yet (#4604).
- **Existing components:** a component takes its type from its product, and no shipped product changes type. A lab's Gantry switches become Network Switch on its next start.
- **Customer's own type:** theirs and the shipped one sit in separate namespaces, and the name still reaches theirs.
- **Proof:** new tests show the type under Network Device (failed before), the lab Gantry switches classed as switches and a switch filling the shipped slot that asks for a network device (both failed before), and a customer's type surviving two boots (a guard, passed before too).
- **Ran:** go vet, migration check (no new migration), make gen, web typecheck, and the seed, storage, API, lab catalog, template, simulator and docs lint packages.
- **Not green here:** one API test (sign-in through a real Dex server) cannot download its image in this sandbox. One web test (PollTest, is pending while the outpost runs it) fails here on Node 22; this PR changes no file under web, and CI runs Node 26.
- **Docs screenshots:** the check reports 40 shots stale, most from earlier merges. Main recaptures them after merge, and a guard refuses a PR that edits them.
- **Theme:** the light screenshots set the light theme by hand; the console has no toggle for it.
- **Docs:** only the generated reference changes.

query-cost: none (a catalog row, no query changed)

Component types, dark and light:

![types dark](https://raw.githubusercontent.com/hyperscaleav/omniglass/fb8c8a9a96ebb0d31e73025f128ad9c0591053d5/.github/screenshots/4606/component-types-dark.png)
![types light](https://raw.githubusercontent.com/hyperscaleav/omniglass/fb8c8a9a96ebb0d31e73025f128ad9c0591053d5/.github/screenshots/4606/component-types-light.png)

A switch product, dark and light:

![product dark](https://raw.githubusercontent.com/hyperscaleav/omniglass/fb8c8a9a96ebb0d31e73025f128ad9c0591053d5/.github/screenshots/4606/product-dark.png)
![product light](https://raw.githubusercontent.com/hyperscaleav/omniglass/fb8c8a9a96ebb0d31e73025f128ad9c0591053d5/.github/screenshots/4606/product-light.png)

</details>
