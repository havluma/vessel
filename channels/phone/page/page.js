"use strict";

const $ = (id) => document.getElementById(id);
const log = $("log"), lines = $("lines"), waiting = $("waiting"), state = $("state"), box = $("box");

// node makes an element with children (nodes or text: text is always drawn as text).
function node(tag, cls, ...children) {
  const el = document.createElement(tag);
  if (cls) el.className = cls;
  el.append(...children);
  return el;
}

function link(href, text) {
  const a = node("a", "", text);
  a.href = href;
  a.target = "_blank";
  a.rel = "noopener noreferrer";
  return a;
}

// inline puts one line's text in el, with **bold**, `code`, [text](url) and plain http(s) links.
function inline(el, text) {
  const mark = /\*\*(.+?)\*\*|`([^`]+)`|\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)|(https?:\/\/[^\s<>"]*[^\s<>".,;:!?)\]}'*])/g;
  let at = 0;
  for (const m of text.matchAll(mark)) {
    el.append(text.slice(at, m.index));
    if (m[1]) el.append(inline(node("strong"), m[1]));
    else if (m[2]) el.append(node("code", "", m[2]));
    else if (m[3]) el.append(link(m[4], m[3]));
    else el.append(link(m[5], m[5]));
    at = m.index + m[0].length;
  }
  el.append(text.slice(at));
  return el;
}

// draw puts text in el: paragraphs with their line breaks, lists, headings and fenced code.
function draw(el, text) {
  let block = null, kind = ""; // the block that is open
  for (const line of text.split("\n")) {
    if (line.trim().startsWith("```")) {
      if (kind === "pre") { block = null; kind = ""; continue; }
      block = node("code"); kind = "pre";
      el.append(node("pre", "", block));
      continue;
    }
    if (kind === "pre") { block.append(line + "\n"); continue; }
    const item = line.match(/^\s*(?:[-*•]|(\d+)[.)])\s+(.*)$/), head = line.match(/^#{1,6}\s+(.*)$/);
    if (item) {
      const list = item[1] ? "ol" : "ul";
      if (kind !== list) {
        block = node(list); kind = list;
        if (item[1]) block.start = Number(item[1]);
        el.append(block);
      }
      block.append(inline(node("li"), item[2]));
    } else if (head) {
      el.append(node("p", "", inline(node("strong"), head[1])));
      block = null; kind = "";
    } else if (!line.trim()) {
      if (kind === "p") { block = null; kind = ""; } // a list goes on over an empty line
    } else if ((kind === "ul" || kind === "ol") && /^\s+/.test(line)) {
      block.lastChild.append(node("br")); // the next line of an item
      inline(block.lastChild, line.trim());
    } else {
      if (kind === "p") block.append(node("br"));
      else { block = node("p"); kind = "p"; el.append(block); }
      inline(block, line);
    }
  }
  return el;
}

function when(ms) {
  const t = new Date(ms), clock = { hour: "2-digit", minute: "2-digit" };
  const today = t.toDateString() === new Date().toDateString();
  return t.toLocaleString([], today ? clock : { weekday: "short", day: "numeric", month: "short", ...clock });
}

const said = (me, text, below) => {
  const el = draw(node("div", me ? "said me" : "said"), text);
  el.append(node("div", "when", below));
  return el;
};

// keepDown does change and stays at the end of the conversation when it was there (or must). atEnd is
// kept from the last scroll: when the keyboard opens the log has already shrunk as it is heard of.
let atEnd = true;
log.addEventListener("scroll", () => { atEnd = log.scrollHeight - log.scrollTop - log.clientHeight < 80; });
function keepDown(change, must) {
  const down = must || atEnd;
  change();
  if (down) log.scrollTop = log.scrollHeight;
}

// The words sent and not yet seen in the conversation, and the last that failed: {id, text, el}.
const sent = [];
let failed = null;

function drop(m) {
  const i = sent.indexOf(m);
  if (i < 0) return false;
  sent.splice(i, 1);
  m.el.remove();
  return true;
}

// think shows that an answer is awaited: the last line of the conversation is the person's own. The page
// can't see the vessel work, so after thinkMost it stops moving and says only that no answer came yet.
const thinking = $("thinking"), thinkMost = 10 * 60000;
function think() {
  const end = lines.lastChild, mine = end !== null && end.classList.contains("me");
  const on = mine && Date.now() - Number(end.dataset.time) < thinkMost;
  const text = on ? "thinking…" : mine ? "no answer yet" : "";
  const moves = on && stream.readyState === EventSource.OPEN;
  if (thinking.textContent === text && thinking.classList.contains("on") === moves) return;
  keepDown(() => {
    thinking.textContent = text;
    thinking.hidden = !text;
    thinking.classList.toggle("on", moves);
  });
}

// show puts a line of the conversation at its time; the person's own takes the place of what was sent.
function show(d) {
  const el = said(d.me, d.text, when(d.time) + (d.me ? " ✓" : ""));
  el.dataset.time = d.time;
  keepDown(() => {
    if (d.me) {
      const mine = sent.find((m) => m.text === d.text);
      if (mine) drop(mine);
      else if (failed && failed.text === d.text) { // the server had it after all
        if (box.value.trim() === d.text) box.value = "";
        failed = null;
        state.textContent = "";
      }
    }
    let before = lines.lastChild;
    while (before && Number(before.dataset.time) > d.time) before = before.previousSibling;
    if (before) before.after(el);
    else lines.prepend(el);
  });
  think();
}

let stream = null, last = "", heard = 0;

// listen opens the stream from the last line seen. The browser tries again by itself after a break,
// but not after an error answer (the harbor restarts), nor when a sleeping phone's line went dead.
function listen() {
  if (stream) stream.close();
  heard = Date.now();
  stream = new EventSource("events" + (last ? "?after=" + encodeURIComponent(last) : ""));
  const hear = () => { heard = Date.now(); };
  stream.onopen = () => { hear(); state.textContent = ""; think(); };
  stream.addEventListener("beat", hear);
  stream.onmessage = (e) => {
    hear();
    last = e.lastEventId;
    show(JSON.parse(e.data));
  };
  stream.onerror = () => { state.textContent = "not connected, trying again…"; think(); };
}

setInterval(() => {
  const closed = stream.readyState === EventSource.CLOSED;
  if (!document.hidden && (Date.now() - heard > 45000 || closed && Date.now() - heard > 3000)) listen();
  think();
}, 3000);
document.addEventListener("visibilitychange", () => { if (!document.hidden) listen(); });

async function send() {
  const text = box.value.trim();
  if (!text) return;
  const again = failed && failed.text === text; // the same id: taken once
  const m = { id: again ? failed.id : crypto.randomUUID(), text, el: said(true, text, "sending…") };
  failed = null;
  state.textContent = "";
  box.value = "";
  sent.push(m);
  keepDown(() => waiting.append(m.el), true);
  try {
    const r = await fetch("say", {
      method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ id: m.id, text }), signal: AbortSignal.timeout(15000),
    });
    if (!r.ok) throw new Error(r.status === 413 ? "too long" : "error " + r.status);
    m.el.style.opacity = 1;
    m.el.lastChild.textContent = "✓";
  } catch (e) {
    if (!drop(m)) return; // it is in the conversation: only the answer was lost
    failed = m;
    box.value = box.value.trim() ? text + "\n" + box.value : text;
    state.textContent = "not sent (" + (/^(too|error)/.test(e.message) ? e.message : "no connection") + "), it is still in the box";
  }
}

$("form").addEventListener("submit", (e) => { e.preventDefault(); send(); });
$("send").addEventListener("pointerdown", (e) => e.preventDefault()); // the keyboard stays up
box.addEventListener("keydown", (e) => { if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) { e.preventDefault(); send(); } });
new ResizeObserver(() => keepDown(() => {})).observe(log);
listen();
