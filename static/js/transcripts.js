import { clock, read } from "./transcript-api.js";

const panel = document.querySelector("[data-transcript]");
const list = panel.querySelector("div");
const status = panel.querySelector("[role=status]");
const beginning = panel.querySelector(".beginning");
const more = panel.querySelector(".more");
const target = Number(panel.dataset.start) * 1000;
// Include a little context even for a link hours into a livestream.
const start = Math.max(0, target - 15000);
let params = { limit: 100, start_ms: start };

function passage(segment) {
  const row = document.createElement("p");
  const link = document.createElement("a");
  link.className = "transcript-time";
  link.href = "?t=" + Math.floor(segment.start_ms / 1000);
  link.textContent = clock(segment.start_ms);
  row.append(link, " ", segment.text);
  return row;
}

async function load(page) {
  beginning.disabled = more.disabled = true;
  try {
    const result = await read(encodeURIComponent(panel.dataset.transcript), page);
    if (!result) {
      panel.hidden = true;
      return;
    }
    const { data, meta } = result;
    if (!page.cursor) list.replaceChildren();
    // Playback links round down to seconds. Prefer a segment starting
    // in that second over the tail of the preceding one.
    const current = data.segments.find(s => s.start_ms >= target && s.start_ms < target + 1000)
      ?? data.segments.find(s => s.start_ms <= target && target < s.end_ms);
    for (const segment of data.segments) {
      const row = passage(segment);
      if (target && segment === current) row.setAttribute("aria-current", "time");
      list.append(row);
    }
    status.textContent = data.transcript.status === "reviewed" ? "Reviewed transcript." : "Machine-corrected transcript.";
    if (!list.childElementCount) status.textContent = "No transcript at this time.";
    params = page;
    if (meta.next_cursor) params.cursor = meta.next_cursor;
    beginning.hidden = !page.start_ms;
    more.hidden = !meta.next_cursor;
    more.textContent = "Load more";
  } catch {
    status.textContent = "Couldn’t load the transcript.";
    more.textContent = "Retry";
    more.hidden = false;
    params = page;
  } finally {
    beginning.disabled = more.disabled = false;
  }
  panel.hidden = false;
}

beginning.onclick = () => load({ limit: 100 });
more.onclick = () => load(params);
load(params);
