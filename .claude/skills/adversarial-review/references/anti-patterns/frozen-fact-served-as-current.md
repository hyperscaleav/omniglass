## frozen-fact-served-as-current (fixed; found by the #1035 review, regressed and fixed in the #821, #456, #1297, #1626, #1644, #1645, #1646 and #2884 reviews, open again from the #1629 review as #1673)

- **Cue:** a read that serves a latest-ever sample (a certificate's days left, a handshake's
  result) beside a gate or state that stops the probe from refreshing it.
- **Failure:** under a certificate gate the tls probe connects only, so the last accepted
  certificate's expiry and days left freeze; the panel kept showing "212 days left" in green
  beside a rejected endpoint whose component now offers another certificate entirely.
- **Fix:** tie the fact to what can refresh it: withhold it (or label it with its age) while the
  gate holds (`composeTLS`, internal/api/reachability.go), and have the surface name the refusal
  instead of reading as nothing measured.
- **Second instance (#821):** a gate that stops a transport's only probe. Beneath an snmp auth
  gate the get carries the refused community, so nothing was sent and nothing landed: the verdict
  stayed up and the row read responding against a powered-off agent. Fix: give the held tick its
  own reading (the held rung lands down, rejected, `collectSNMPRung`, internal/outpost/snmp.go; as
  udp's gated rung does), so the verdict follows.
- **Third instance (#456):** an owner-level reduction over every instance of a key. A deleted
  endpoint's last reading is frozen (nothing prunes a series' latest row, and a changed transport
  is a delete and a new endpoint), so a worst-case or any-agrees reduction over every instance
  that ever wrote kept a component in drift, or settled a command, on what a removed connection
  once saw. Fix: reduce over live observers only, an instance that names a transport the owner
  has no endpoint of being a retired one (`latestObservedPerInstanceSQL`,
  internal/storage/instance_values.go). Age is no test on a transition-only property, where a
  live, unchanged value carries an old ts. The residual, fixed in #1217: an endpoint that still
  exists but whose driver's current spec no longer emits the key kept its last reading live, so the
  same predicate now asks the spec (`driverEmitsSQL`, internal/storage/instance_values.go), with a
  native probe key and a driverless endpoint staying live. Cue: a liveness test that checks the
  observer exists but not that it still writes the thing read.
- **Fourth instance (#1297):** a generic read that lists every observed key. The properties read
  first listed every key an owner has an observed row of, so the native probe keys came with it:
  under a certificate gate `tls-certificate-expiry` read as the component's current value, the
  fact `composeTLS` withholds, and `ssh-host-key` kept the first-use key after a `:retry`. Fix:
  leave the reserved family (`writerclass.ReservedNames`) out of a read that is not their own
  surface (`seriesKeysSQL`, internal/storage/current_values.go); the reachability read stays the
  one place a probe key reads, gated.
- **Fifth instance (#1626):** a gauge written only while it has a value. The command queue's
  pending age was written only while a command waited, so a drained queue's last age stood as the
  key's latest sample and a rule on it never cleared. Fix: write the zero reading when nothing
  waits (`CommandQueueMetrics`, internal/storage/command_health.go), as the sibling check-in age
  does.
- **Sixth instance (#1629, open as #1673):** a rule's pending streak on a series that stops
  arriving. The retention pass writes `retention-behind` only for the lanes it ran, so a lane that
  read 1 and then left the report (its type override removed, its window stored out of range, the
  metric window out of range for the compaction flags) keeps a pending fire streak: the rule sweep
  fires it with no fresh sample, and the clear only runs at ingest, so the warning never clears.
  Cue: a flag written per member of a set that can shrink, read by a rule whose clear needs a sample.
- **Seventh instance (#1644):** a latest-sample read over a count written only when nonzero. The
  Platform health view took each key's latest sample, but the window counts (overruns, skips,
  drops, publish failures, expired commands) write nothing for a window that counted nothing, so a
  outpost that dropped five batches last week showed five under Spool Drops for good; and a
  `distinct on` per key kept one instance of a split count, showing unexecuted 1 for an expired
  total of 3. Fix: a window count reads only within two report windows of the read, and a key is
  the sum of its instances at its newest time (`platformFigures`, `PlatformWindowKeys`,
  internal/storage/platform_view.go), the window set held to the catalog's "reported only when
  nonzero" by test.
- **Eighth instance (#1645, fixed in review):** the seventh's read, again, on a sibling surface. The
  Platform health server panels read each (key, instance)'s latest sample with no horizon, so a
  key the server writes only for a window that observed something (ingest lag when a batch lands,
  a drop reason, a slow query, a route's timing) kept its last figure once the fleet went quiet,
  and the page never shows a figure's time. Fix: `PlatformServerKey.Window` marks those keys and
  `serverFigures` leaves out such a sample, per instance, past `platformWindowHorizon`; the gauges
  and the hourly retention facts stay. Cue: a new read of a platform key set that does not reuse
  the horizon the first read of the same writers needed.
- **Ninth instance (#1647):** a since-start counter difference served as a window's loss. The
  closed loop's received-not-settled gap read the sim's lifetime residual (received less settled
  less in flight) at the window's end, so one request the sim once left unsettled read as a fault
  in every window after, over a cumulative received count. Fix: subtract the residual already
  standing at the window's start, and take the in figure from the start's read
  (`startUnsettled`, internal/closedloop/reconcile.go; `Ratios`, internal/closedloop/ratio.go).
- **Tenth instance (#2884, fixed in review):** a perspective keyed by a stored string that embeds a
  renamable name. A fanned row's source is `<managing component name>/<endpoint>`, written under the name the
  component had then, so keying the property lane's guard and the owner-level reads on the raw source
  split a renamed managing component into two, and the old one's frozen reading stayed live under a
  liveness test keyed by the component's id. Cue: a series, guard or distinct-on keyed on a text
  column that a renamable entity's name is written into, beside an id column the liveness test
  reads. Fix: compare a fanned row's source by its managing component's id and endpoint (`sourceKeySQL`,
  `sameObserverSQL`, internal/storage/instance_values.go and property_samples.go).
- **Instance (#2895):** the port rule's disruption hold first counted a dependent reading up as
  explaining its port with no time bound, so a cable pulled under a device reached another way
  (or an outpost gone silent on a last "up") held the port alarm forever. Fixed by counting only an
  up read after the port's own down, within a lag budget (`portHeld`).
