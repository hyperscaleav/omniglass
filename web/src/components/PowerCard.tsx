import { For, Show, createSignal } from "solid-js";
import { revalidate } from "@solidjs/router";
import Eyebrow from "./Eyebrow";
import Button from "./Button";
import { RefreshCw } from "./icons";
import { useRead } from "../lib/read";
import { can, useMe } from "../lib/auth";
import { confirmAction } from "../lib/confirm";
import { toast } from "../lib/toast";
import { describeError } from "../lib/format";
import { valueWords } from "../lib/value_format";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { endHref } from "../lib/relationships";
import { stateTone } from "../lib/ports";
import { componentCommandsKeys, issueCommand } from "../lib/commands";
import { CYCLE_LABEL, componentPowerLive, type PowerSupply } from "../lib/power";

// The Power card (#3753): the PDU outlet or switch port that feeds this
// component, what it reports there, and the button that turns it off and on.
// Not drawn on a component nothing feeds. The server says whether it can be
// cycled and why not; the card says that and nothing of its own.
const HINT =
  "What feeds this component, as its power connections say: a PDU outlet, or a switch port that powers it over PoE. A power cycle turns that outlet or port off and on again, and settles once it was seen off and then on.";

const TONE = { good: "badge-success", bad: "badge-error", plain: "badge-ghost" } as const;

// "outlet 4", or "the outlet" of a PDU the reader may not open (ADR-4472).
const at = (s: PowerSupply) => (s.port ? `${s.port_word} ${s.port}` : `the ${s.port_word}`);
const capital = (w: string) => w.charAt(0).toUpperCase() + w.slice(1);
// The server's reason as a sentence. One that opens with the PDU's own name is
// left as that name is spelled.
const sentence = (why: string) => (/^(outlet|port|the|this|no|its) /.test(why) ? capital(why) : why);

// What else the restart takes down, asked with the cycle; nothing for none.
const losesNetwork = (n = 0) =>
  n === 0 ? "" : ` ${n} ${n === 1 ? "device loses its" : "devices lose their"} network while it restarts.`;

// The reads and the send address the component by id, as the page's others do;
// the name is what the question shows.
export default function PowerCard(props: { id: string; name: string }) {
  const me = useMe();
  // Live, so the outlet's state and current move as its PDU reads them.
  const powerQ = useRead(componentPowerLive, () => !!props.id && ([props.id] as const));
  const supplies = () => powerQ.data?.supplies ?? [];
  const command = () => powerQ.data?.command_type as PowerSupply["command_type"] | undefined;
  const [sending, setSending] = createSignal(false);

  const cycle = async () => {
    const type = command();
    const s = supplies()[0];
    if (!type || !s) return;
    const id = props.id;
    const ok = await confirmAction({
      title: `${CYCLE_LABEL[type]} ${props.name}?`,
      body: `${capital(at(s))} on ${entityLabel({ name: s.feeder, label: s.feeder_label })} turns off, then on again.${losesNetwork(powerQ.data?.network_dependents)}`,
      confirmLabel: CYCLE_LABEL[type],
    });
    if (!ok) return;
    setSending(true);
    try {
      await issueCommand(id, { command_type: type });
      toast.success(`${CYCLE_LABEL[type]} sent.`);
    } catch (e) {
      toast.error(describeError(e));
    } finally {
      setSending(false);
      void powerQ.refetch();
      void revalidate(componentCommandsKeys(id));
    }
  };

  const Feeder = (p: { s: PowerSupply }) => (
    <Show when={p.s.feeder_id} fallback={entityLabel({ name: p.s.feeder, label: p.s.feeder_label })}>
      {(id) => <a href={withBase(endHref("component", id()))} class="link link-primary">{entityLabel({ name: p.s.feeder, label: p.s.feeder_label })}</a>}
    </Show>
  );

  return (
    <Show when={!!powerQ.error || supplies().length > 0}>
      <section data-testid="leaf-power" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label="Power" hint={HINT} />
        <Show when={powerQ.error}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read what feeds it: {describeError(err())}</span>
              <Button reads size="xs" icon={RefreshCw} onClick={() => void powerQ.refetch()}>Retry</Button>
            </div>
          )}
        </Show>
        <ul class="mt-2 flex flex-col gap-1.5">
          <For each={supplies()}>
            {(s) => (
              <li class="flex flex-wrap items-center gap-x-3 gap-y-1">
                <span><Feeder s={s} /></span>
                <Show when={s.port}>
                  <span class="font-data">{capital(at(s))}</span>
                </Show>
                <Show when={s.state}>
                  {(state) => <span class={`badge badge-sm badge-soft ${TONE[stateTone(state())]}`}>{valueWords(state())}</span>}
                </Show>
                <Show when={s.current !== undefined}>
                  <span class="font-data tabular-nums">{valueWords(s.current, "A")}</span>
                </Show>
              </li>
            )}
          </For>
        </ul>
        <Show when={command()}>
          {(type) => (
            <div class="mt-2.5 flex flex-wrap items-center gap-x-3 gap-y-1">
              <Show when={can(me.data, "command", "issue")}>
                <Button intent="warn" size="sm" loading={sending()} disabled={!!powerQ.data?.refusal} onClick={() => void cycle()}>
                  {CYCLE_LABEL[type()]}
                </Button>
              </Show>
              <Show when={powerQ.data?.refusal}>
                {(why) => <span class="text-xs text-muted" data-testid="power-refusal">{sentence(why())}</span>}
              </Show>
            </div>
          )}
        </Show>
        <Show when={!command() && powerQ.data?.refusal}>
          {(why) => <p class="mt-2 text-xs text-muted" data-testid="power-refusal">{sentence(why())}</p>}
        </Show>
      </section>
    </Show>
  );
}
