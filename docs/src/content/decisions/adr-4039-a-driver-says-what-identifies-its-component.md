---
title: "A driver says what identifies its component"
date: 2026-12-24
status: "Accepted"
summary: "A driver spec can list the keys that tell one component from another, beside its stars. One that lists none has a default: the serial number, then the hostname or IP address. The first lines of a component's page show their values on every tab, off the glance read. The card that listed every property a component reports is gone from Overview."
refs: [4039, 3069, 3624, 4036]
---

- **Date:** 2026-12-24 | **Status:** Accepted | **Pages:** [the driver spec](/developer/integration/driver-spec/#identity), [explore your fleet](/user-guide/basics/fleet/#which-component-it-is), [drivers](/admin-guide/catalog/drivers/), [collection](/concepts/collection/)
- **Context:** the What it is card on a component's Overview listed every property with a value. So a serial
  number sat among call states and video inputs, a typed serial number hid the reported one, and the card was
  on one tab. What identifies a component depends on what it is, and only the driver knows that.
- **Decision:** (#4039)
  1. **The driver lists the keys.** `identity` follows the rules `stars` does ([ADR-3069](/developer/architecture/decisions/adr-3069/)),
     and a key cannot be in both lists.
  2. **A driver that lists nothing has a default:** the serial number, then the hostname, or the IP address when
     there is no hostname. So has a component with no driver. The server holds it in one place, and the driver
     read says it. A driver's own list replaces it, with no cap.
  3. **The key is placed, not the value.** A star needs the driver that lists the key to have read the value.
     Identity does not: a serial number someone typed counts too, in the place the driver gives it. The
     component's own drivers come first, then the lists of the drivers of the components that report on it.
  4. **A typed value never hides a reported one.** When they differ, the read returns both. The page marks the
     typed one, and its hint has both. No words sit beside a value on the page.
  5. **It is one read.** The component glance view returns `identity` beside the stars, from the same rows, so
     the values cost no request of their own on any tab.
  6. **An endpoint says its address and driver on Collection.** The reachability read returns the driver's name,
     so a reader who may not list endpoints sees it too.
- **Rejected:** a flag on the property type, since a MAC address identifies a codec and not a switch with one per
  port. A list on the product, since whoever adds a product would have to know which keys its driver emits. The
  keys a driver matches records on, since a match may use a room's ID, which names no one device. The endpoint's
  address in place of a missing `ip-address`: it is what we dial, so it can be a name, a gateway or a cloud
  address that many components share, and a component can have several. It is on Collection.
