import { clock, read } from "./transcript-api.js";

const get = selector => document.querySelector(".archive " + selector);
const form = get("form");
const { q } = form.elements;
const entries = get(".entries");
const suggestions = get("#suggestions");
const more = get(".more");
const status = get("[role=status]");
let controller, timer, cursor;

function add({ transcript, section, summary }) {
  const item = get("#result").content.cloneNode(true);
  const link = item.querySelector(".talk");
  const image = item.querySelector("img");
  const video = new URL(section.timestamp_url).searchParams.get("v");
  image.onerror = () => image.remove();
  image.src = "https://i.ytimg.com/vi/" + encodeURIComponent(video) + "/hqdefault.jpg";
  link.href = transcript.recording_id ? "/watch/" + encodeURIComponent(transcript.recording_id) : transcript.video_url;
  link.querySelector("small").textContent = transcript.event_name.replace(/^bitcoin\+\+\s*/i, "").split(",")[0] || transcript.conference_tag;
  link.querySelector("h2").textContent = transcript.title;
  link.querySelector("p").textContent = summary;

  const details = item.querySelector("details");
  if (section.kind === "intro") {
    details.remove();
  } else {
    details.querySelector("p").textContent = section.title || section.excerpt;
    const jump = details.querySelector("a");
    jump.textContent = "Play at " + clock(section.start_ms);
    jump.href = transcript.recording_id ? link.href + "?t=" + Math.floor(section.start_ms / 1000) : section.timestamp_url;
  }
  entries.append(item);
}

async function load(signal) {
  more.disabled = true;
  const filters = { q: q.value.trim(), limit: 12 };
  if (cursor) filters.cursor = cursor;
  try {
    const { data, meta } = await read("talks", filters, signal);
    if (signal.aborted) return;
    data.matches.forEach(add);
    cursor = meta.next_cursor;
    more.textContent = "Load more talks";
    more.hidden = !cursor;
    const count = entries.childElementCount;
    get(".disclosure").hidden = !count;
    status.textContent = count ? count + (cursor ? "+" : "") + (count === 1 ? " talk" : " talks") + " for “" + filters.q + "”" :
      "No talks found. Try fewer words or a different spelling.";
  } catch {
    if (signal.aborted) return;
    status.textContent = "Couldn’t load results. Please try again.";
    more.hidden = false;
    more.textContent = "Retry";
  } finally {
    if (!signal.aborted) more.disabled = false;
  }
}
function update(now) {
  clearTimeout(timer);
  controller?.abort();
  controller = new AbortController();
  const { signal } = controller;
  const term = q.value.trim();
  get(".erase").hidden = !q.value;
  get(".disclosure").hidden = true;
  cursor = null;
  more.hidden = true;
  entries.replaceChildren();
  suggestions.replaceChildren();
  const params = new URLSearchParams();
  if (term) params.set("q", term);
  history.replaceState(null, "", params.size ? "/watch?" + params : "/watch");
  if (!term) {
    status.textContent = "Search talk titles, summaries and transcripts across Bitcoin++ events.";
    return;
  }
  status.textContent = "Searching…";
  timer = setTimeout(() => {
    load(signal);
    if (term.length >= 2 && !now) {
      read("suggest", { q: term }, signal).then(({ data }) => {
        if (!signal.aborted) suggestions.replaceChildren(...data.suggestions.map(value => new Option(value, value)));
      }).catch(() => {}); // Search remains available without autocomplete.
    }
  }, now ? 0 : 280);
}
more.onclick = () => load(controller.signal);
form.onsubmit = e => { e.preventDefault(); update(true); };
q.oninput = () => update(false);
get(".erase").onclick = () => { q.value = ""; q.focus(); update(true); };
update(true);
