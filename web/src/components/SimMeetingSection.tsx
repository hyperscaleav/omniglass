import { Show, createEffect, createMemo, createSignal } from "solid-js";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import FieldRow from "./FieldRow";
import KVStacked from "./KVStacked";
import SegmentedControl from "./ui/SegmentedControl";
import { describeError, fmtClock, fmtCount } from "../lib/format";
import { setRead, revalidated } from "../lib/read";
import { endSimMeeting, simMeetingQuery, setSimMeetingPeople, startSimMeeting, wholeNumber, type SimMeeting, type SimMeetingOrigin } from "../lib/simulation";

const ORIGIN_LABEL: Record<SimMeetingOrigin, string> = { booked: "Booked", "walk-in": "Walk-in" };
const ORIGINS = (["booked", "walk-in"] as const).map((value) => ({ value, label: ORIGIN_LABEL[value] }));
const MAX_PEOPLE = 1000;
const MAX_MINUTES = 480;

// SimMeetingSection: the meeting in the simulated room this component is in, and
// the ways to start one, change who is in it and end it (#4301). Drawn only for a
// room that holds meetings; a person who may not change the whole room sees the
// running meeting and no control.
export default function SimMeetingSection(props: { id: string; meeting: SimMeeting }) {
  const may = () => props.meeting.actions?.includes("update") ?? false;
  const running = () => props.meeting.meeting;
  const [people, setPeople] = createSignal("6");
  const [minutes, setMinutes] = createSignal("60");
  const [origin, setOrigin] = createSignal<SimMeetingOrigin>("booked");
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  // The field follows the meeting's own count when that changes, and never a
  // poll that says the same, so typing is not undone.
  const attendees = createMemo(() => running()?.attendees);
  createEffect(attendees, (n) => { if (n) setPeople(String(n)); });

  const peopleN = () => wholeNumber(people(), 1, MAX_PEOPLE);
  const minutesN = () => wholeNumber(minutes(), 1, MAX_MINUTES);

  async function act(run: () => Promise<SimMeeting | void>) {
    setBusy(true);
    setErr(null);
    try {
      const now = await run();
      if (now) setRead(simMeetingQuery, [props.id], now);
      else await revalidated(simMeetingQuery.keyFor(props.id));
    } catch (e) {
      setErr(describeError(e));
      // A refusal is often a room that changed since it was read.
      void revalidated(simMeetingQuery.keyFor(props.id));
    } finally {
      setBusy(false);
    }
  }

  const PeopleField = (f: { label: string }) => (
    <div class="w-24"><FieldRow label={f.label} eyebrow error={peopleN() === undefined ? `1 to ${MAX_PEOPLE}` : undefined}>
      <input class="input input-bordered w-full font-data" inputmode="numeric" autocomplete="off" data-draft="kept" value={people()} onInput={(e) => setPeople(e.currentTarget.value)} />
    </FieldRow></div>
  );

  return (
    <Show when={props.meeting.room && (may() || running())}>
      <section class="flex flex-col gap-3" data-testid="sim-meeting">
        <Eyebrow
          label="Meeting"
          hint="The meeting in this component's simulated room. Every simulated component in the room acts it out, and its values follow as they are next collected. A walk-in is on no booking. After it ends, components take a few minutes to go idle."
        />
        <Show when={err()}><div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div></Show>
        <Show
          when={running()}
          fallback={
            <div class="flex flex-wrap items-start gap-3">
              <PeopleField label="People" />
              <div class="w-24"><FieldRow label="Minutes" eyebrow error={minutesN() === undefined ? `1 to ${MAX_MINUTES}` : undefined}>
                <input class="input input-bordered w-full font-data" inputmode="numeric" autocomplete="off" data-draft="kept" value={minutes()} onInput={(e) => setMinutes(e.currentTarget.value)} />
              </FieldRow></div>
              <div class="flex h-10 items-center gap-3 sm:mt-6">
                <SegmentedControl label="Type" options={ORIGINS} value={origin()} onChange={(v) => setOrigin(v as SimMeetingOrigin)} />
                <Button intent="action" loading={busy()} disabled={peopleN() === undefined || minutesN() === undefined} onClick={() => void act(() => startSimMeeting(props.id, { attendees: peopleN()!, minutes: minutesN()!, origin: origin() }))}>Start</Button>
              </div>
            </div>
          }
        >
          {(m) => (
            <>
              <div class="grid grid-cols-3 gap-x-4 gap-y-3">
                <KVStacked label="People" value={<span class="font-data tnum" data-testid="sim-meeting-people">{fmtCount(m().attendees)}</span>} />
                <KVStacked label="Type" value={ORIGIN_LABEL[m().origin]} />
                <KVStacked label="Ends" value={<span class="tnum">{fmtClock(m().end)}</span>} />
              </div>
              <Show when={may()}>
                <div class="flex flex-wrap items-start gap-3">
                  <Show when={m().by_hand}>
                    <PeopleField label="Change to" />
                    <Button class="mt-7" loading={busy()} disabled={peopleN() === undefined || peopleN() === m().attendees} onClick={() => void act(() => setSimMeetingPeople(props.id, peopleN()!))}>Set people</Button>
                  </Show>
                  <Button class={m().by_hand ? "mt-7" : undefined} intent="danger" loading={busy()} onClick={() => void act(() => endSimMeeting(props.id))}>End meeting</Button>
                </div>
              </Show>
            </>
          )}
        </Show>
      </section>
    </Show>
  );
}
