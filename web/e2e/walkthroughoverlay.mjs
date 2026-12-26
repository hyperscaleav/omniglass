// What the viewer sees drawn over the console (#924): the cursor, the ring, the
// caption, the terminal panel and the progress bar.

// Runs `go`, a step that may replace the document (a reload, a back), so that a
// new document opens with `calls` (the overlay's state, [method, argument]
// pairs) already drawn, with no fade (#4080). They travel in session storage,
// which outlives the document; the init script takes them as it installs. A
// back inside the app keeps its document, so they are cleared here too, or a
// later page load would open with them.
export async function turnPage(page, calls, go) {
  // The title card's blank document has no storage, and nothing to carry.
  await page.evaluate((c) => {
    try {
      sessionStorage.setItem('walkthrough-carry', JSON.stringify(c));
    } catch {}
  }, calls);
  try {
    await go();
  } finally {
    await page.evaluate(() => {
      try {
        sessionStorage.removeItem('walkthrough-carry');
      } catch {}
    });
  }
}

// The overlay, installed in every document the recording loads. It lives in a
// shadow root on <html> (outside <body>, which the app owns), so the console's
// styles never reach it and it never reaches them.
export const OVERLAY = () => {
  // Installed once per document: setContent (the title card) replaces the
  // document but keeps the window, so a leftover handle alone is not enough.
  if (window.__walkthrough && document.querySelector('[data-walkthrough-overlay]')) return;
  const install = () => {
    const host = document.createElement('div');
    host.setAttribute('data-walkthrough-overlay', '');
    host.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647';
    const root = host.attachShadow({ mode: 'open' });
    root.innerHTML = `<style>
      *{box-sizing:border-box}
      .cur{position:fixed;left:0;top:0;width:26px;height:26px;margin:-13px 0 0 -13px;border-radius:50%;
        background:rgba(255,255,255,.92);border:3px solid #080c16;box-shadow:0 0 0 2px #21cab9,0 4px 14px rgba(0,0,0,.55);
        opacity:0;transition-property:transform;transition-timing-function:cubic-bezier(.4,0,.2,1)}
      .rip{position:fixed;width:26px;height:26px;margin:-13px 0 0 -13px;border-radius:50%;border:3px solid #21cab9;
        animation:rip .7s ease-out forwards}
      @keyframes rip{from{transform:scale(1);opacity:1}to{transform:scale(3.4);opacity:0}}
      .ring{position:fixed;border:2px solid #21cab9;border-radius:8px;box-shadow:0 0 0 4px rgba(33,202,185,.22);
        opacity:0;transition:opacity .2s}
      .cap{position:fixed;left:50%;bottom:28px;transform:translateX(-50%);max-width:1080px;min-width:360px;
        display:flex;align-items:center;gap:16px;padding:14px 22px;border-radius:12px;
        background:rgba(4,7,14,.9);border:1px solid rgba(33,202,185,.45);box-shadow:0 8px 28px rgba(0,0,0,.5);
        color:#f2f6fb;font:500 20px/1.4 "IBM Plex Sans",ui-sans-serif,system-ui,sans-serif;
        opacity:0;transition:opacity .25s}
      .n{flex:none;color:#21cab9;font:600 14px/1 "JetBrains Mono",ui-monospace,monospace;letter-spacing:.04em}
      .scrim{position:fixed;inset:0;border:0;outline:0;background-color:rgba(0,0,0,0);transition-property:background-color;transition-timing-function:ease-out}
      .term{position:fixed;left:50%;top:56px;transform:translateX(-50%);width:min(1100px,calc(100vw - 80px));
        max-height:calc(100vh - 200px);overflow:hidden;padding:16px 20px;border-radius:12px;
        background:rgba(8,12,22,.96);border:1px solid rgba(33,202,185,.45);box-shadow:0 12px 40px rgba(0,0,0,.6);
        color:#d8e1ee;font:400 16px/1.5 "JetBrains Mono",ui-monospace,monospace;white-space:pre-wrap;overflow-wrap:anywhere;
        opacity:0;transition:opacity .25s}
.bar{position:fixed;left:0;right:0;bottom:0;height:6px;display:flex;gap:3px;padding:0 3px;opacity:.95}
      .bar .seg{flex:1;height:100%;background:rgba(255,255,255,.14);border-radius:3px;overflow:hidden}
      .bar .fill{height:100%;width:0;background:#21cab9}
      .term .p{color:#21cab9}
      .term .o{color:#aab6c8}
    </style><div class="scrim"></div><div class="ring"></div><div class="term"><span class="p">$ </span><span class="c"></span><div class="o"></div></div><div class="cap"><span class="n"></span><span class="t"></span></div><div class="bar"></div><div class="cur"></div>`;
    document.documentElement.appendChild(host);
    const cur = root.querySelector('.cur');
    cur.style.transform = `translate(${innerWidth / 2}px,${innerHeight / 2}px)`;
    const ring = root.querySelector('.ring');
    const cap = root.querySelector('.cap');
    window.__walkthrough = {
      cursor({ x, y, ms, hide }) {
        cur.style.transitionDuration = `${ms}ms`;
        cur.style.transform = `translate(${x}px,${y}px)`;
        cur.style.opacity = hide ? '0' : '1';
      },
      progress({ index, total, frac, ms }) {
        const bar = root.querySelector('.bar');
        while (bar.children.length < total) {
          const seg = document.createElement('div');
          seg.className = 'seg';
          seg.appendChild(document.createElement('div')).className = 'fill';
          bar.appendChild(seg);
        }
        [...bar.children].forEach((seg, i) => {
          const fill = seg.firstChild;
          fill.style.transition = 'none';
          fill.style.width = i < index ? '100%' : i > index ? '0%' : `${frac * 100}%`;
        });
        const cur = bar.children[index]?.firstChild;
        if (cur && ms > 0) {
          void cur.offsetWidth; // apply the start width before the transition
          cur.style.transition = `width ${ms}ms linear`;
          cur.style.width = '100%';
        }
      },
      // Dims the page under the panel and the caption; null brightens it and
      // says whether it was dim.
      dim(d) {
        const scrim = root.querySelector('.scrim');
        const was = scrim.style.backgroundColor !== '' && !scrim.style.backgroundColor.endsWith(', 0)');
        if (d) scrim.style.transitionDuration = `${d.ms}ms`;
        scrim.style.backgroundColor = `rgba(0,0,0,${d ? d.alpha : 0})`;
        return was;
      },
      term(t) {
        const term = root.querySelector('.term');
        clearInterval(window.__walkthroughTyping);
        if (!t) {
          term.style.opacity = '0';
          return;
        }
        const c = term.querySelector('.c');
        const o = term.querySelector('.o');
        c.textContent = '';
        o.textContent = '';
        term.style.opacity = '1';
        const chars = [...t.cmd];
        const every = chars.length ? Math.max(1, t.typeMs / chars.length) : 1;
        let i = 0;
        window.__walkthroughTyping = setInterval(() => {
          c.textContent = chars.slice(0, ++i).join('');
          if (i >= chars.length) {
            clearInterval(window.__walkthroughTyping);
            o.textContent = '\n' + t.out.join('\n');
          }
        }, every);
      },
      ripple({ x, y }) {
        const r = document.createElement('div');
        r.className = 'rip';
        r.style.left = `${x}px`;
        r.style.top = `${y}px`;
        root.appendChild(r);
        setTimeout(() => r.remove(), 800);
      },
      ring(box) {
        if (!box) {
          ring.style.opacity = '0';
          return;
        }
        const pad = 4;
        Object.assign(ring.style, { left: `${box.x - pad}px`, top: `${box.y - pad}px`, width: `${box.width + 2 * pad}px`, height: `${box.height + 2 * pad}px`, opacity: '1' });
      },
      caption(c) {
        if (!c) {
          cap.style.opacity = '0';
          return;
        }
        cap.querySelector('.n').textContent = `${c.n}/${c.total}`;
        cap.querySelector('.t').textContent = c.text;
        cap.style.opacity = '1';
      },
    };
    carried();
  };
  // Draws what turnPage carried over from the last document.
  const carried = () => {
    let calls = null;
    try {
      calls = JSON.parse(sessionStorage.getItem('walkthrough-carry'));
      sessionStorage.removeItem('walkthrough-carry');
    } catch {
      return; // the title card's blank document has no storage
    }
    if (!calls) return;
    const cap = document.querySelector('[data-walkthrough-overlay]').shadowRoot.querySelector('.cap');
    cap.style.transition = 'none';
    for (const [method, arg] of calls) window.__walkthrough[method](arg);
    void cap.offsetWidth; // lay it out before the fade comes back
    cap.style.transition = '';
  };
  if (document.documentElement) install();
  else document.addEventListener('DOMContentLoaded', install, { once: true });
};
