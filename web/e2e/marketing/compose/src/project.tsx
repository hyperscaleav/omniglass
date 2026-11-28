// The marketing captures' camera (#2299). One scene: the recorded loop, laid
// out in viewport pixels and rendered at `scale` times them (the pixels the
// frames were taken at, #2868), and the camera moves render.mjs computed from the
// recorder's focus log (cameraTrack in web/e2e/marketinglib.mjs). A move eases
// the video's scale and position together, so the frame glides onto a box.
// While the camera is on a box, the rest of the capture dims (the move's
// spot), so the eye lands on what changed. A wait the recorder played faster
// (a lapse) shows a clock in the bottom-right corner, its hand spinning and its
// label naming the time the lapse covers ("+3 min"), for as long as it runs.
// The pointer is drawn here too, not into the page (#2879): an arrow that
// glides from point to point and a ripple where it presses, both inside the
// stage so they zoom with the capture, at the render's frame rate however few
// frames a second the capture managed.
import { all, createRef, easeInOutCubic, easeOutCubic, linear, makeProject, useScene, Vector2, waitFor } from '@revideo/core';
import type { ThreadGenerator } from '@revideo/core';
import { Circle, Line, makeScene2D, Node, Rect, Txt, Video } from '@revideo/2d';

type Box = { x: number; y: number; width: number; height: number };
type Move = { at: number; dur: number; scale: number; x: number; y: number; spot: Box | null };
type Badge = { from: number; to: number; speed: number; label?: string };
type Glide = { at: number; dur: number; x: number; y: number };
type Press = { at: number; x: number; y: number };

// The arrow, its tip at the origin: the shape the console's pointer has.
const ARROW: [number, number][] = [[0, 0], [14, 8.2], [7.8, 9.8], [5.4, 15.8]];
// The press's ripple: a teal ring and a soft fill that spread from the pointer
// and fade, large enough to read in a clip played at a third of its size.
const RIPPLE = { size: 48, from: 0.3, to: 1.9, seconds: 0.65 };

const shot = makeScene2D('shot', function* (view) {
  const vars = useScene().variables;
  const src = vars.get('src', '')();
  const width = vars.get('width', 1440)();
  const height = vars.get('height', 900)();
  const duration = vars.get('duration', 0)();
  const moves = vars.get<Move[]>('moves', [])();
  const badges = vars.get<Badge[]>('badges', [])();
  const dim = vars.get('dim', 0.5)();
  const scale = vars.get('scale', 1)();
  const glides = vars.get<Glide[]>('glides', [])();
  const presses = vars.get<Press[]>('presses', [])();

  // A point (x, y) of the capture, in viewport pixels, at the frame's centre:
  // the stage shifts by the point's offset from centre, times the scale.
  const at = (m: Move) => new Vector2(-(m.x - width / 2) * m.scale, -(m.y - height / 2) * m.scale);
  // A box of the capture, in the stage's own coordinates (its centre is 0, 0).
  const centre = (b: Box) => new Vector2(b.x + b.width / 2 - width / 2, b.y + b.height / 2 - height / 2);

  const root = createRef<Node>();
  const stage = createRef<Node>();
  const shade = createRef<Node>();
  const hole = createRef<Rect>();
  const badge = createRef<Rect>();
  const label = createRef<Txt>();
  const hand = createRef<Line>();
  const arrow = createRef<Node>();
  const rings = presses.map(() => createRef<Circle>());
  // A point of the capture, in the stage's own coordinates.
  const point = (p: { x: number; y: number }) => new Vector2(p.x - width / 2, p.y - height / 2);
  // Everything below is in viewport pixels; the root scales it to the render's.
  view.add(<Node ref={root} scale={scale} />);
  root().add(
    <Node ref={stage}>
      <Video src={src} width={width} height={height} play />
      {/* The shade is drawn on its own (cached), so the hole cut from it
          shows the video through, not the backdrop. */}
      <Node ref={shade} cache opacity={0}>
        <Rect width={width} height={height} fill="#000" />
        <Rect ref={hole} width={width} height={height} radius={10} fill="#000" compositeOperation="destination-out" />
      </Node>
      {/* Above the shade: the pointer is never dimmed. */}
      {presses.map((p, i) => (
        <Circle ref={rings[i]} position={point(p)} size={RIPPLE.size} stroke="#21cab9" lineWidth={3} fill="rgba(33,202,185,.18)" opacity={0} />
      ))}
      <Node ref={arrow} position={glides.length ? point(glides[0]) : new Vector2(-width, -height)}>
        <Line points={ARROW} closed fill="#fff" stroke="#0b1020" lineWidth={1.4} lineJoin="round" shadowColor="rgba(0,0,0,.55)" shadowBlur={2} shadowOffset={[0, 1]} />
      </Node>
    </Node>,
  );
  root().add(
    <Rect ref={badge} x={width / 2 - 130} y={height / 2 - 56} width={200} height={60} radius={30} fill="rgba(8,12,22,.82)" stroke="#21cab9" lineWidth={2} opacity={0}>
      <Circle x={-62} width={34} height={34} stroke="#21cab9" lineWidth={3} />
      <Line ref={hand} x={-62} points={[[0, 0], [0, -11]]} stroke="#e6f7f5" lineWidth={3} lineCap="round" />
      <Txt ref={label} x={22} fill="#e6f7f5" fontSize={24} fontFamily="Inter, system-ui, sans-serif" fontWeight={600} />
    </Rect>,
  );

  function* camera(): ThreadGenerator {
    let t = 0;
    for (const m of moves) {
      yield* waitFor(Math.max(0, m.at - t));
      const lit = m.spot ? [hole().position(centre(m.spot), m.dur, easeInOutCubic), hole().size([m.spot.width, m.spot.height], m.dur, easeInOutCubic)] : [];
      yield* all(
        stage().scale(m.scale, m.dur, easeInOutCubic),
        stage().position(at(m), m.dur, easeInOutCubic),
        shade().opacity(m.spot ? dim : 0, m.dur, easeInOutCubic),
        ...lit,
      );
      t = m.at + m.dur;
    }
    yield* waitFor(Math.max(0, duration - t));
  }

  function* pointer(): ThreadGenerator {
    let t = 0;
    for (const g of glides) {
      yield* waitFor(Math.max(0, g.at - t));
      if (g.dur > 0) yield* arrow().position(point(g), g.dur, easeInOutCubic);
      else arrow().position(point(g));
      t = Math.max(t, g.at) + g.dur;
    }
  }

  function* ripple(i: number): ThreadGenerator {
    yield* waitFor(presses[i].at);
    rings[i]().scale(RIPPLE.from).opacity(1);
    // A press in the clip's last moments fades by its end, never past it.
    const seconds = Math.max(0.05, Math.min(RIPPLE.seconds, duration - presses[i].at));
    yield* all(rings[i]().scale(RIPPLE.to, seconds, easeOutCubic), rings[i]().opacity(0, seconds, easeOutCubic));
  }

  function* lapses(): ThreadGenerator {
    let t = 0;
    for (const b of badges) {
      yield* waitFor(Math.max(0, b.from - t));
      label().text(b.label ?? `${b.speed}× speed`);
      hand().rotation(0);
      const held = Math.max(0, b.to - b.from - 0.4);
      yield* badge().opacity(1, 0.2);
      // The hand sweeps two turns a second while the lapse runs.
      yield* all(waitFor(held), hand().rotation(720 * Math.max(held, 0.2), Math.max(held, 0.2), linear));
      yield* badge().opacity(0, 0.2);
      t = b.to;
    }
  }

  yield* all(camera(), lapses(), pointer(), ...presses.map((_, i) => ripple(i)));
});

export default makeProject({ scenes: [shot] });
