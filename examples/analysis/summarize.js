const files = require("fs");
const entries = await files.list("logs", { recursive: true, maxEntries: 101 });
if (entries.length > 100) throw new Error("too many entries for this example");

const data = entries.filter(item => !item.isDir);
const logs = data.filter(item => item.name.endsWith(".jsonl"));
if (!logs.length) throw new Error("no JSONL logs");

async function summarize(file) {
  const { content, truncated } = await files.read(file.path, { maxBytes: 8192 });
  if (truncated) throw new Error("incomplete read: " + file.path);

  let requests = 0;
  let failures = 0;
  for (const [index, line] of content.split(/\r?\n/).entries()) {
    if (!line.trim()) continue;
    let row;
    try {
      row = JSON.parse(line);
    } catch {
      throw new Error(file.path + ":" + (index + 1) + " invalid JSON");
    }
    if (!row || !Number.isInteger(row.status) || row.status < 100 || row.status > 599) {
      throw new Error(file.path + ":" + (index + 1) + " invalid HTTP status");
    }
    requests++;
    if (row.status >= 500) failures++;
  }
  return { requests, failures };
}

const totals = await Promise.all(logs.map(summarize));
({
  directories: entries.length - data.length,
  files: data.length,
  jsonl: logs.length,
  requests: totals.reduce((n, file) => n + file.requests, 0),
  failures: totals.reduce((n, file) => n + file.failures, 0),
});
