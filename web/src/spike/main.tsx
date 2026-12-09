// The spike's own entry (spike.html), so the rest of the console can stay on
// Solid 1 code while this page runs on Solid 2.
import { render } from "@solidjs/web";
import { createRouter, hashHistory } from "@solidjs/router";
import SpikeSystem from "./SpikeSystem";

const Router = createRouter({ routes: [{ path: "/system/:name", component: SpikeSystem }], history: hashHistory() });

render(() => <Router>{(props) => <>{props.children}</>}</Router>, document.getElementById("root")!);
