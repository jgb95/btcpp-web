export async function read(path, params, signal) {
  const query = new URLSearchParams(params);
  const response = await fetch("/api/v1/transcripts/" + path + "?" + query, { signal, credentials: "omit" });
  if (response.status === 404) return null;
  if (!response.ok) throw new Error("Transcript request failed");
  return response.json();
}

export function clock(ms) {
  const seconds = Math.floor(ms / 1000);
  const parts = [Math.floor(seconds / 60) % 60, seconds % 60];
  if (seconds >= 3600) parts.unshift(Math.floor(seconds / 3600));
  return parts.map((v, i) => String(v).padStart(i ? 2 : 1, "0")).join(":");
}
