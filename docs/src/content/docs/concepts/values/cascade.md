---
title: Cascade
description: "How a value set once, high in the fleet, resolves onto every entity below it, and how the resolve view explains which binding won."
sidebar:
  order: 501
---

The **cascade** lets an operator set a value once, high up, have it apply to everything below, shadow
it on any one entity, and then see exactly why a given value won. It resolves
[variables, secrets](/concepts/values/variables/), [tags](/concepts/values/tags/) and
[where an endpoint is collected](#placement-is-a-cascaded-value) today; the same
primitive resolves [settings](/concepts/values/settings/) along the user axis instead of the fleet.

## The structural chain

A value is a **binding**: a cell owned at one rung of the fleet on the exclusive arc
([core entities](/concepts/fleet/core-entities/#ownership-the-exclusive-arc)). Resolution runs for a
component over its containment path, least specific first, and the most specific binding wins:

```text
band 0  platform         the install-wide binding
band 1  location tree    campus -> building -> floor -> room      (deepest wins)
band 2  system           the one system resolved against
band 3  component tree   chassis -> card                          (deepest wins, the leaf)
```

- **`platform` is a rung, not a floor.** It is an admin's decision for the whole install, written
  only with `platform:<action>` from a grant over the whole install, on top of the resource's own
  permission ([ADR-0057](/developer/architecture/decisions/adr-0057/),
  [ADR-4209](/developer/architecture/decisions/adr-4209/)).
- **There is no root location.** The location tree is a forest of tops, so a binding at one campus
  misses the next, and a top added next quarter starts uncovered. "Everything" is `platform`.
- **Within a band, depth decides**: the nearest binding up the tree wins, weight-free.
- **Secrets have no system band.** A credential authenticates a session with the device itself, and
  the system a shared component serves is the wrong owner for it.

- **The system band is one system.** A system inside another takes no variable or tag from the
  outer one, and neither do its components. Each system keeps its own ([ADR-4569](/developer/architecture/decisions/adr-4569/)).
- **Placement has no system band either.** A system is a set of parts, and each part is collected
  where it is, so no outpost binding is owned by a system.

The precedence is a lexicographic key, `(band, depth)` today, compared field by field, so however
deep a tree runs it never overruns into another band.

## Structural multi-membership (a component in N systems)

A component can be a member of several systems
([membership](/concepts/fleet/core-entities/#membership-what-a-slot-attaches-to)), but the chain it
resolves over is single-valued: two seeds in one band would leave the fold with no tiebreak. So the
resolution **takes the system to resolve against**. Given one, it resolves through that system, and
only if the component is a member. Given none, it seeds from the component's **primary** membership,
which is all `is_primary` is for. `GET /components/{name}/effective-tags?system=<ref>` takes a system
today; the variable and secret reads resolve against the primary.

## Combinators

What is resolved decides how bindings combine:

- **Variables and secrets: scalar shadow.** One value per name; the most specific binding wins.
- **Tags: union on key, shadow on value.** Keys accumulate down the chain; for each key the most
  specific binding's value wins ([tags](/concepts/values/tags/)).

## Placement is a cascaded value

Which outpost collects an endpoint is a cascaded value. An operator binds an outpost once, at the
platform, at a location or at a component, and every endpoint under it is collected there
([outposts](/concepts/collection/outposts/#where-an-endpoint-is-collected)). It uses the same bands
and the same depth rule as the rest, with three differences. It has no system band. An endpoint's own
pin, set on the endpoint itself, sits above every band and wins. And a driver that declares the server
sits just below the pin and above every band ([ADR-3555](/developer/architecture/decisions/adr-3555/)).

The binding is its own table, `outpost_binding`, one per owner, and its value is a real key to an
outpost. A binding with no outpost means the server collects there, and it still beats a binding
above it. Nothing is stored on the endpoint: the winner is worked out on every read, so a new binding
moves the endpoints under it with no copy step. The resolve view for it is
`GET /components/{name}/effective-placement`.

## Bindings cascade; declarations do not

Two structures sit side by side, and only one is the cascade. The **binding side** is every rung
above: something somebody decided, ordered by how specific the deployment is. The **declaration
side** is what a thing *is* absent any decision: a **default**, a column on a definition row. A
default is not a rung. It shadows nothing and nothing shadows it; the cascade falls through to it
when no rung bound anything. "An admin chose this for everything" and "nobody chose, so the type's
declaration stands" are different facts.

A default lives on a definition row, so a kind with no definition table has none:

| Kind | Where its default is declared |
|---|---|
| [setting](/concepts/values/settings/) | The `default:` tag on its field of the `Settings` struct |
| [property](/concepts/fleet/core-entities/#declared-properties-the-classifier-contracts-and-the-declared-rows) | The classifier contract's `default_value` (`product_property` and its siblings), read by `EffectiveProperties` |
| [variable](/concepts/values/variables/), secret, [tag](/concepts/values/tags/) | None |

A property type carries a name, data type and validation, but no value: a default is what a thing
is under a contract, and the contract is the classifier's.

## The resolve view

For a component and a key, the resolve view returns the effective value, the winning binding (its
owner, band and depth), and the ordered bindings it shadowed. Each of
`GET /components/{name}/effective-variables`, `.../effective-secrets` and `.../effective-tags`
returns that list, every entry marked `winner` or shadowed, and the console draws it as the
ResolutionPanel on the component's detail. `GET /components/{name}/effective-placement` does the same
for the outpost that collects the component's endpoints. A secret's entries are masked like every other secret
read. Where the console shows a cascaded value on its own (the outpost that collects an endpoint, for
example), it shows only the value. Hover it, or focus it with the keyboard, to see where it was set,
and follow the link to the owner it names (press Enter on the focused value to go there from the keyboard). The panel above is the place to see the whole chain. To use it, see [variables](/admin-guide/values/variables/) and [secrets](/admin-guide/values/secrets/).

## A worked example

Codec RM204 sits in Room RM204, on Floor 3 of the HQ Building on the HQ Campus, and is a member of
the Huddle Room system.

```text
RM204: precedence, most specific wins
===================================================================
 band  depth  binding owner                 poll-interval  credential
 ----  -----  ----------------------------  -------------  ----------
 3     0      component RM204               -              -
 2     0      system Huddle Room            30s            -
 1     0      location Room RM204           -              -
 1     1      location Floor 3              -              vault-b
 1     3      location HQ Campus (a top)    -              vault-a
 0     -      platform                      60s            vault-z
===================================================================
 effective: poll-interval = 30s     (system; shadowed platform 60s)
            credential    = vault-b (Floor 3; shadowed HQ Campus, platform)
```

The credential binding at HQ Campus covers HQ and nothing else; every other top location is covered
only by the `platform` binding. The learner's [lab](/developer/contributing/lab/) carries three such tops (the
headquarters, a regional office and a branch office), and its training scene binds the tag
`environment` to `staging` at the regional office while the platform's `prod` covers the other two,
so the rule is inspectable.

## Limits today

- **Rules do not cascade.** Event and calc rules are not bound on the cascade, so a rung cannot accumulate rules or suppress one by name. Tracked in [#10](https://github.com/hyperscaleav/omniglass/issues/10).
- **No classifier bands.** A product's or a standard's binding does not apply to its components or conforming systems; the chain holds only the location, system, component and platform bands. Property values do not resolve across owners, and secrets and variables have no classifier bands. Tracked in [#1255](https://github.com/hyperscaleav/omniglass/issues/1255) and [#184](https://github.com/hyperscaleav/omniglass/issues/184).
- **Groups do not overlay the cascade.** A group has no weight on the cascade, so a group cannot beat or lose to a deployment binding. Tracked in [#10](https://github.com/hyperscaleav/omniglass/issues/10).

## Service hours are a cascaded value

The schedule a location or a system is in service by resolves the same way: the closest service hours win, a
system before the locations above it, and the platform last. A system inside another takes nothing from
the outer one. The
[schedules page](/admin-guide/catalog/schedules/#service-hours) has the order.
