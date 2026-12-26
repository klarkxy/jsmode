// Use a fresh --workdir. Never reuse a previous run's logs.
const files = require("fs");
if ((await files.stat("logs")).exists) {
  throw new Error("logs already exists; choose a fresh workdir");
}

const batches = [
  ["api", [200, 503, 200]],
  ["worker", [500, 204]],
];
for (const [service, statuses] of batches) {
  const rows = statuses.map(status => JSON.stringify({ status }));
  await files.write("logs/" + service + "/requests.jsonl", rows.join("\n") + "\n");
}
await files.write("logs/notes.txt", "Synthetic requests only.\n");
({ generated: batches.length });
